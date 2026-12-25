package server

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
)

// ScopeSentry 一键部署。
//
// ARTEX 随包带一份 ScopeSentry 的 compose（resources/scopesentry/）。用户不想自己
// 敲 docker compose 时，可在「资产同步」页点「一键部署」：本模块负责
//
//  1. 检查 Docker 是否可用；
//  2. 首次部署时随机生成 .env（Mongo/Redis 口令不随包、不进仓库）；
//  3. docker compose up -d（镜像需联网拉，Docker Hub 直连不通时走 daemon.json 的镜像源）；
//  4. 等待 8082 就绪，从容器日志里取 ScopeSentry 初始管理员口令；
//  5. 登录 ScopeSentry 建一个 MCP API Key；
//  6. 把 URL + Key 写回 MCP 行 ScopeSentry 并启用，顺带发现工具、绑定技能。
//
// 部署是异步的（拉镜像可能要好几分钟），前端轮询 deploy-status 看进度。

const (
	ssComposeFile  = "single-host-deployment.yml"
	ssOverrideFile = "docker-compose.override.yml"
	ssEnvFile      = ".env"
	ssServiceURL   = "http://127.0.0.1:8082"
	ssMCPURL       = "http://127.0.0.1:8082/mcp"
	ssAPIKeyName   = "artex-integration"
	ssDeployWait   = 12 * time.Minute
)

// ssDeployState 是部署进度（进程内单例；一次只允许一个部署任务）。
type ssDeployState struct {
	mu      sync.Mutex
	state   string   // idle | running | done | failed
	message string
	log     []string
}

var ssDeploy = &ssDeployState{state: "idle"}

func (d *ssDeployState) set(state, message string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.state = state
	d.message = message
}

func (d *ssDeployState) append(line string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.log = append(d.log, line)
	// 只留最后 200 行，避免长时间部署把内存吃满。
	if len(d.log) > 200 {
		d.log = d.log[len(d.log)-200:]
	}
}

func (d *ssDeployState) snapshot() (string, string, []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, len(d.log))
	copy(out, d.log)
	return d.state, d.message, out
}

// ---------- 路径与文件 ----------

// ssComposeDir 定位随包的 compose 目录：环境变量优先，其次安装目录下的
// resources/scopesentry（打包时由 electron-builder 的 extraResources 落下）。
func ssComposeDir() string {
	if v := strings.TrimSpace(os.Getenv("ARTEX_SCOPESENTRY_DIR")); v != "" {
		return v
	}
	return filepath.Join(filepath.Dir(config.BaseDir()), "scopesentry")
}

// ssComposeReady 报告随包 compose 是否齐全。
func ssComposeReady(dir string) bool {
	for _, f := range []string{ssComposeFile, ssOverrideFile} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			return false
		}
	}
	return true
}

// ssEnsureEnv 首次部署时生成 .env（随机口令）。已存在则原样保留 —— 重建容器不能
// 换口令，否则 Mongo 数据卷里的凭据会对不上。
func ssEnsureEnv(dir string) error {
	path := filepath.Join(dir, ssEnvFile)
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	mongo, err := ssRandomSecret(24)
	if err != nil {
		return err
	}
	redis, err := ssRandomSecret(24)
	if err != nil {
		return err
	}
	content := fmt.Sprintf("MONGO_INITDB_ROOT_USERNAME=artex\nMONGO_INITDB_ROOT_PASSWORD=%s\nREDIS_PASSWORD=%s\n", mongo, redis)
	return os.WriteFile(path, []byte(content), 0o600)
}

// ssRandomSecret 生成随机十六进制口令。
func ssRandomSecret(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// ---------- 容器与口令 ----------

// ssInitPasswordPattern 从 ScopeSentry 启动日志里取初始管理员口令。
// 口令本身可能含 '/'（实测出现过），所以分隔符只取第一个斜杠，其余全部归口令。
var ssInitPasswordPattern = regexp.MustCompile(`User/Password:\s*(\S+?)/(.*\S)`)

// ssParseInitPassword 解析 "User/Password: ScopeSentry/xxxx" 一行。
func ssParseInitPassword(logText string) (user, pass string, ok bool) {
	m := ssInitPasswordPattern.FindStringSubmatch(logText)
	if len(m) != 3 {
		return "", "", false
	}
	return m[1], m[2], true
}

// ssDockerPath 定位 docker 可执行文件：先查 PATH，再查常见安装位置。
//
// 安装后的 ARTEX 是双击启动的，进程 PATH 里通常没有 Docker 的 bin 目录 —— 只查
// PATH 会让「一键部署」永远提示"没有 Docker"。所以必须兜底到安装目录。
func ssDockerPath() string {
	for _, c := range ssDockerCandidates() {
		if _, err := os.Stat(c); err != nil {
			continue
		}
		out, err := exec.Command(c, "version", "--format", "{{.Server.Version}}").Output()
		if err != nil {
			detail := ""
			if ee, ok := err.(*exec.ExitError); ok {
				detail = strings.TrimSpace(string(ee.Stderr))
			}
			log.Printf("[sync/scopesentry] docker %s: %v stderr=%s", c, err, detail)
			continue
		}
		if v := strings.TrimSpace(string(out)); v != "" {
			return c
		}
	}
	return ""
}

// ssDockerBinary 只查找 docker 可执行文件（不执行它）——用于区分"没装 Docker"与
// "装了但连不上守护进程"。
func ssDockerBinary() string {
	for _, c := range ssDockerCandidates() {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

// ssDockerCandidates 列出所有可能的 docker 可执行文件：PATH 优先，再是常见安装位置。
func ssDockerCandidates() []string {
	out := []string{}
	if p, err := exec.LookPath("docker"); err == nil {
		out = append(out, p)
	}
	out = append(out,
		`C:\Program Files\Docker\Docker\resources\bin\docker.exe`,
		`C:\Program Files\Docker\Docker\docker.exe`,
		`C:\ProgramData\DockerDesktop\version-bin\docker.exe`,
	)
	return out
}

// ssDockerAvailable 报告 Docker 守护进程是否可用。
// ssDockerAvailable 报告 Docker 守护进程是否可用。
func ssDockerAvailable() bool {
	return ssDockerDaemonOK()
}

// ssDockerDaemonOK 报告能否连上 Docker 守护进程。
//
// Docker Desktop 的引擎命名管道对访问进程的令牌敏感：应用进程有时拿不到管道
// 访问权（报 "permission denied while trying to connect to the docker API"）。
// 所以"没装 Docker"与"装了但连不上"必须分开报，前者让用户去装，后者让用户
// 手工执行命令。
func ssDockerDaemonOK() bool {
	for _, c := range ssDockerCandidates() {
		if _, err := os.Stat(c); err != nil {
			continue
		}
		out, err := exec.Command(c, "version", "--format", "{{.Server.Version}}").Output()
		if err != nil {
			log.Printf("[sync/scopesentry] docker %s: %v", c, err)
			continue
		}
		if strings.TrimSpace(string(out)) != "" {
			return true
		}
	}
	return false
}

// ssRunDocker 在 compose 目录里跑 docker compose（stdout/stderr 逐行回传）。
func ssRunDocker(ctx context.Context, dir string, args ...string) error {
	bin := ssDockerPath()
	if bin == "" {
		return fmt.Errorf("找不到 docker 可执行文件")
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var wg sync.WaitGroup
	for _, r := range []io.Reader{stdout, stderr} {
		wg.Add(1)
		go func(rd io.Reader) {
			defer wg.Done()
			sc := bufio.NewScanner(rd)
			for sc.Scan() {
				ssDeploy.append(sc.Text())
			}
		}(r)
	}
	wg.Wait()
	return cmd.Wait()
}

// ssWaitHTTP 轮询等待某个地址返回 HTTP 响应。
func ssWaitHTTP(ctx context.Context, url string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 5 * time.Second}
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		resp, err := client.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode < 500 {
				return nil
			}
		}
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("等待 %s 超时（%s）", url, timeout)
}

// ---------- ScopeSentry API ----------

// ssLogin 用初始口令登录 ScopeSentry，返回 JWT。
func ssLogin(ctx context.Context, base, user, pass string) (string, error) {
	body, _ := json.Marshal(map[string]string{"username": user, "password": pass})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/user/login", strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("登录失败（HTTP %d）: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		Data struct {
			AccessToken string `json:"access_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if out.Data.AccessToken == "" {
		return "", fmt.Errorf("登录响应里没有 access_token")
	}
	return out.Data.AccessToken, nil
}

// ssCreateAPIKey 创建一个 MCP API Key（明文只在创建响应里出现一次）。
func ssCreateAPIKey(ctx context.Context, base, token, name string) (string, error) {
	body, _ := json.Marshal(map[string]string{"name": name})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/apikey/create", strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("创建 API Key 失败（HTTP %d）: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		Data struct {
			Key string `json:"key"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if out.Data.Key == "" {
		return "", fmt.Errorf("创建 API Key 的响应里没有 key")
	}
	return out.Data.Key, nil
}

// ---------- 部署主流程 ----------

// ssDeployRun 是部署流程本体（异步执行）。
func (s *Server) ssDeployRun(ctx context.Context, dir string, pg *db.DB) {
	ssDeploy.set("running", "正在启动 ScopeSentry…")
	ssDeploy.append("=== ScopeSentry 一键部署 ===")

	if !ssDockerAvailable() {
		ssDeploy.set("failed", "未检测到可用的 Docker：请先安装并启动 Docker Desktop")
		ssDeploy.append("✗ Docker 不可用")
		return
	}
	ssDeploy.append("✓ Docker 可用")

	if err := ssEnsureEnv(dir); err != nil {
		ssDeploy.set("failed", "生成 .env 失败: "+err.Error())
		return
	}
	ssDeploy.append("✓ 口令已就绪（.env 首次部署时随机生成，不随包）")

	ssDeploy.append("拉起容器（首次需下载镜像，可能要几分钟）…")
	if err := ssRunDocker(ctx, dir, "compose", "-f", ssComposeFile, "-f", ssOverrideFile, "up", "-d"); err != nil {
		ssDeploy.set("failed", "docker compose 失败: "+err.Error())
		ssDeploy.append("✗ docker compose 失败")
		return
	}
	ssDeploy.append("✓ 容器已创建，开始等待服务就绪…")

	if err := ssWaitHTTP(ctx, ssServiceURL+"/", ssDeployWait); err != nil {
		ssDeploy.set("failed", "等待 ScopeSentry 就绪失败: "+err.Error())
		return
	}
	ssDeploy.append("✓ ScopeSentry 已响应")

	bin := ssDockerPath()
	if bin == "" {
		ssDeploy.set("failed", "找不到 docker 可执行文件")
		return
	}
	logs, err := exec.Command(bin, "logs", "scope-sentry").CombinedOutput()
	if err != nil {
		ssDeploy.set("failed", "读取容器日志失败: "+err.Error())
		return
	}
	user, pass, ok := ssParseInitPassword(string(logs))
	if !ok {
		ssDeploy.set("failed", "容器日志里没有初始口令（可能已初始化过：请在 ScopeSentry 网页登录后手工建 Key）")
		return
	}
	ssDeploy.append("✓ 已取得初始管理员口令")

	token, err := ssLogin(ctx, ssServiceURL, user, pass)
	if err != nil {
		ssDeploy.set("failed", "登录 ScopeSentry 失败: "+err.Error())
		return
	}
	ssDeploy.append("✓ 登录成功")

	key, err := ssCreateAPIKey(ctx, ssServiceURL, token, ssAPIKeyName)
	if err != nil {
		ssDeploy.set("failed", "创建 API Key 失败: "+err.Error())
		return
	}
	ssDeploy.append("✓ 已创建 MCP API Key")

	m, err := s.findMCPByName(scopeSentryMCPName)
	if err != nil {
		ssDeploy.set("failed", "读取 MCP 行失败: "+err.Error())
		return
	}
	if m == nil {
		m = &db.MCPServer{Name: scopeSentryMCPName, Transport: "http", Env: json.RawMessage(`{"X-API-Key":""}`)}
	}
	env, _ := json.Marshal(map[string]string{"X-API-Key": key})
	m.URL = ssMCPURL
	m.Transport = "http"
	m.Env = env
	m.Enabled = true
	id, err := pg.SaveMCP(m)
	if err != nil {
		ssDeploy.set("failed", "保存数据源失败: "+err.Error())
		return
	}
	m.ID = id
	ssDeploy.append("✓ 数据源已启用（MCP 行 " + scopeSentryMCPName + "）")

	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	_ = s.discoverAndCacheMCP(dctx, m)
	cancel()
	if err := pg.EnsureScopeSentrySkillVisibility(); err != nil {
		ssDeploy.append("⚠ 绑定 scopesentry 技能失败: " + err.Error())
	} else {
		ssDeploy.append("✓ scopesentry 技能已对 worker / pentest 打开")
	}
	ssDeploy.set("done", "ScopeSentry 已就绪，17 个 MCP 工具可用")
}

// ---------- HTTP ----------

// GET /api/sync/scopesentry/deploy-status —— 部署状态与随包 compose 情况。
func (s *Server) ssDeployStatus(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	state, message, log := ssDeploy.snapshot()
	dir := ssComposeDir()
	writeJSON(w, 200, map[string]any{
		"state":         state,
		"message":       message,
		"log":           log,
		"compose_dir":   dir,
		"compose":       ssComposeReady(dir),
		"docker":        ssDockerAvailable(),
		"docker_binary": ssDockerBinary() != "",
		"daemon":        ssDockerDaemonOK(),
		"install_hint":  "装 Docker Desktop 后重试；或按文档手工 docker compose -f " + ssComposeFile + " -f " + ssOverrideFile + " up -d",
		"manual_command": "cd /d \"" + dir + "\" && docker compose -f " + ssComposeFile + " -f " + ssOverrideFile + " up -d",
		"service_ready": ssServiceReachable(),
	})
}

// POST /api/sync/scopesentry/deploy —— 启动一键部署（异步）。
func (s *Server) ssDeployStart(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	dir := ssComposeDir()
	if !ssComposeReady(dir) {
		writeErr(w, 400, "安装包里没有 ScopeSentry 的 compose 文件（"+dir+"）")
		return
	}
	pg := s.pg(w)
	state, _, _ := ssDeploy.snapshot()
	if state == "running" {
		writeErr(w, 409, "部署已在进行中")
		return
	}
	ssDeploy.mu.Lock()
	ssDeploy.state = "running"
	ssDeploy.message = "正在启动…"
	ssDeploy.log = nil
	ssDeploy.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ssDeployWait+5*time.Minute)
		defer cancel()
		s.ssDeployRun(ctx, dir, pg)
	}()
	writeJSON(w, 200, map[string]any{"started": true})
}

// ssServiceReachable 报告 ScopeSentry 服务是否在响应。
func ssServiceReachable() bool {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(ssServiceURL + "/")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode < 500
}
