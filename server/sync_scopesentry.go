package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/mcphttp"
)

// 资产同步（ScopeSentry 数据源）。
//
// ScopeSentry 是一个 ASM 资产测绘平台，通过其 MCP 接口按【项目】/【任务】两个维度
// 拉取子域名、Web 应用、服务等资产，映射为 ARTEX 的公司 + 资产模型。数据源本身是
// 一个名为 "ScopeSentry" 的 http 传输 MCP 行（url + X-API-Key 头保存在 mcp_servers）。
//
// 与 agent 工具层不同，这里用 mcphttp.Client.Call 直接调用 MCP 工具、拿原始 JSON，
// 不触发 AskUser 权限弹窗（后台批量同步）。

const (
	scopeSentryMCPName = "ScopeSentry"
	syncMaxPerType     = 5000 // 单目标单类型的入库保护上限
	syncDefaultPage    = 100
)

// findMCPByName returns the MCP server row with the given name, or nil.
func (s *Server) findMCPByName(name string) (*db.MCPServer, error) {
	all, err := s.m.pg.ListMCP()
	if err != nil {
		return nil, err
	}
	for _, m := range all {
		if m.Name == name {
			return m, nil
		}
	}
	return nil, nil
}

// scopeSentryClient dials the configured ScopeSentry MCP (http transport). The env
// map doubles as HTTP headers (X-API-Key). Callers must Close the client.
func (s *Server) scopeSentryClient(ctx context.Context) (*mcphttp.Client, error) {
	m, err := s.findMCPByName(scopeSentryMCPName)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, fmt.Errorf("数据源 %s 不存在，请先创建", scopeSentryMCPName)
	}
	if m.URL == "" {
		return nil, fmt.Errorf("数据源 %s 未配置 URL，请先配置", scopeSentryMCPName)
	}
	return mcphttp.New(ctx, m.Name, m.URL, jsonStrMap(m.Env), m.Insecure)
}

// envHasValue reports whether the env/header map has any non-empty value
// (i.e. an API key / Authorization header was filled in).
func envHasValue(raw json.RawMessage) bool {
	for _, v := range jsonStrMap(raw) {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// ---------- GET /api/sync/scopesentry/status ----------

func (s *Server) syncSSStatus(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	m, err := s.findMCPByName(scopeSentryMCPName)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	resp := map[string]any{
		"exists":     m != nil,
		"configured": false,
		"enabled":    false,
		"reachable":  false,
		"tools":      []string{},
	}
	if m == nil {
		writeJSON(w, 200, resp)
		return
	}
	configured := m.URL != "" && envHasValue(m.Env)
	resp["configured"] = configured
	resp["enabled"] = m.Enabled
	resp["url"] = m.URL
	if m.Tools != nil {
		resp["tools"] = m.Tools
	}
	// Light reachability probe only when it can actually connect.
	if configured && m.Enabled {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		if cl, cerr := mcphttp.New(ctx, m.Name, m.URL, jsonStrMap(m.Env), m.Insecure); cerr == nil {
			if _, terr := cl.Tools(ctx); terr == nil {
				resp["reachable"] = true
			}
			_ = cl.Close()
		}
	}
	writeJSON(w, 200, resp)
}

// ---------- POST /api/sync/scopesentry/datasource ----------
// Creates the placeholder row if missing, and/or sets URL + API key and enables it.

func (s *Server) syncSSDatasource(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var body struct {
		URL    string `json:"url"`
		APIKey string `json:"api_key"`
	}
	_ = decode(r, &body) // empty body = just create the placeholder
	body.URL = strings.TrimSpace(body.URL)
	body.APIKey = strings.TrimSpace(body.APIKey)

	m, err := s.findMCPByName(scopeSentryMCPName)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if m == nil {
		m = &db.MCPServer{Name: scopeSentryMCPName, Transport: "http", Env: json.RawMessage(`{"X-API-Key":""}`)}
	}
	if body.URL != "" {
		m.URL = body.URL
	}
	if body.APIKey != "" {
		env, _ := json.Marshal(map[string]string{"X-API-Key": body.APIKey})
		m.Env = env
	}
	// Enable only once it can actually be used.
	m.Enabled = m.URL != "" && envHasValue(m.Env)

	id, err := pg.SaveMCP(m)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	m.ID = id
	// Best-effort tool discovery so the status card shows tools right away.
	if m.Enabled {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		_ = s.discoverAndCacheMCP(ctx, m)
		cancel()
		// ScopeSentry is connected for the first time → make the shipped
		// `scopesentry` skill visible to the recon agents so its MCP tools become
		// reachable (still skill-gated). Best-effort: a failure here must not
		// break the datasource save.
		if err := pg.EnsureScopeSentrySkillVisibility(); err != nil {
			log.Printf("[sync/scopesentry] bind scopesentry skill visibility: %v", err)
		}
	}
	writeJSON(w, 200, map[string]any{"id": id, "enabled": m.Enabled})
}

// ---------- GET /api/sync/scopesentry/projects ----------

func (s *Server) syncSSProjects(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	cl, err := s.scopeSentryClient(ctx)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	defer cl.Close()

	args := map[string]any{
		"pageIndex": queryInt(r, "page", 1),
		"pageSize":  queryInt(r, "size", 50),
	}
	if q := r.URL.Query().Get("search"); q != "" {
		args["search"] = q
	}
	text, err := cl.Call(ctx, "list_projects_data", args)
	if err != nil {
		writeErr(w, 502, "list_projects_data 失败: "+err.Error())
		return
	}
	// {result:{All:[{id,name,logo,AssetCount,tag}], <tag>:[...]}, tag:{...}}
	var env struct {
		Result map[string]json.RawMessage `json:"result"`
		Tag    map[string]int             `json:"tag"`
	}
	if err := json.Unmarshal([]byte(text), &env); err != nil {
		writeErr(w, 502, "解析项目列表失败: "+err.Error())
		return
	}
	projects := json.RawMessage("[]")
	if raw, ok := env.Result["All"]; ok && len(raw) > 0 {
		projects = raw
	}
	writeJSON(w, 200, map[string]any{"projects": projects, "tag": env.Tag})
}

// ---------- GET /api/sync/scopesentry/tasks ----------

func (s *Server) syncSSTasks(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	cl, err := s.scopeSentryClient(ctx)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	defer cl.Close()

	args := map[string]any{
		"pageIndex": queryInt(r, "page", 1),
		"pageSize":  queryInt(r, "size", 50),
	}
	if q := r.URL.Query().Get("search"); q != "" {
		args["search"] = q
	}
	text, err := cl.Call(ctx, "list_tasks", args)
	if err != nil {
		writeErr(w, 502, "list_tasks 失败: "+err.Error())
		return
	}
	var env struct {
		List json.RawMessage `json:"list"`
	}
	if err := json.Unmarshal([]byte(text), &env); err != nil {
		writeErr(w, 502, "解析任务列表失败: "+err.Error())
		return
	}
	tasks := env.List
	if len(tasks) == 0 {
		tasks = json.RawMessage("[]")
	}
	writeJSON(w, 200, map[string]any{"tasks": tasks})
}

// ---------- POST /api/sync/scopesentry/sync ----------

type ssSyncReq struct {
	Dimension     string   `json:"dimension"`   // "project" | "task"
	Targets       []string `json:"targets"`     // project ObjectIDs, or task names
	AssetTypes    []string `json:"asset_types"` // subdomain | app | service
	CreateCompany bool     `json:"create_company"`
	PageSize      int      `json:"page_size"`
}

func (s *Server) syncSSRun(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	as := s.assetStore()
	cs := s.companyStore()
	if as == nil || cs == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	var req ssSyncReq
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	if req.Dimension != "project" && req.Dimension != "task" {
		writeErr(w, 400, "dimension 必须是 project 或 task")
		return
	}
	if len(req.Targets) == 0 {
		writeErr(w, 400, "targets 不能为空")
		return
	}
	if len(req.AssetTypes) == 0 {
		req.AssetTypes = []string{"subdomain", "service", "app"}
	}
	pageSize := req.PageSize
	if pageSize <= 0 || pageSize > 500 {
		pageSize = syncDefaultPage
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	cl, err := s.scopeSentryClient(ctx)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	defer cl.Close()

	// Count distinct source items successfully processed per type (updates of
	// already-existing rows still count as processed); "ip" is counted when the
	// deduplicated IP links are flushed below.
	synced := map[string]int{"subdomain": 0, "app": 0, "service": 0, "ip": 0}
	seen := map[string]map[string]bool{"subdomain": {}, "service": {}, "app": {}}
	// Accumulate IP -> set of bound domains in memory so a shared IP is upserted
	// once per run instead of opening a transaction per subdomain occurrence.
	ipLinks := map[string]map[string]bool{}
	var companies []string
	var warnings, errs []string
	madeCompany := false

	for _, target := range req.Targets {
		filter := map[string]any{}
		switch req.Dimension {
		case "project":
			filter["project"] = []string{target}
			if req.CreateCompany {
				name, roots, perr := s.ssProjectMeta(ctx, cl, target)
				if perr != nil {
					warnings = append(warnings, fmt.Sprintf("项目 %s 详情获取失败: %v", target, perr))
				} else if name != "" {
					cid, cerr := cs.UpsertByName(name)
					if cerr != nil {
						warnings = append(warnings, fmt.Sprintf("公司 %s 创建失败: %v", name, cerr))
					} else {
						companies = append(companies, name)
						madeCompany = true
						if len(roots) > 0 {
							cs.AddScope(cid, roots, "scopesentry:"+name)
						}
					}
				}
			}
		case "task":
			filter["task"] = []string{target}
		}

		for _, at := range req.AssetTypes {
			ssType, ok := map[string]string{"subdomain": "subdomain", "service": "asset", "app": "app"}[at]
			if !ok {
				warnings = append(warnings, "未知资产类型，已跳过: "+at)
				continue
			}
			items, truncated, ferr := s.ssPageAll(ctx, cl, ssType, filter, pageSize)
			if ferr != nil {
				errs = append(errs, fmt.Sprintf("%s(%s) 拉取失败: %v", at, target, ferr))
				continue
			}
			if truncated {
				warnings = append(warnings, fmt.Sprintf("%s(%s) 达到 %d 条上限，已截断", at, target, syncMaxPerType))
			}
			for _, raw := range items {
				if e := s.ssIngest(as, at, raw, synced, seen[at], ipLinks); e != "" {
					errs = append(errs, e)
				}
			}
		}
	}

	// Flush unique IP links once per IP with merged bound domains (sorted for
	// deterministic lock ordering).
	ips := make([]string, 0, len(ipLinks))
	for ip := range ipLinks {
		ips = append(ips, ip)
	}
	sort.Strings(ips)
	for _, ip := range ips {
		domains := make([]string, 0, len(ipLinks[ip]))
		for d := range ipLinks[ip] {
			domains = append(domains, d)
		}
		sort.Strings(domains)
		if _, err := as.UpsertIP(db.UpsertIPReq{IP: ip, BoundDomains: domains}); err != nil {
			errs = append(errs, fmt.Sprintf("ip %s 关联失败: %v", ip, err))
			continue
		}
		synced["ip"]++
	}

	// Rebuild company attribution so freshly-synced assets attach to their company
	// (scope was written above; assets came after).
	if madeCompany {
		_ = cs.RecomputeAttribution()
	}

	writeJSON(w, 200, map[string]any{
		"synced":    synced,
		"companies": companies,
		"warnings":  warnings,
		"errors":    errs,
	})
}

// ssProjectMeta fetches a project's display name and its target root domains
// (get_project.target is a newline-separated list) for company + scope creation.
func (s *Server) ssProjectMeta(ctx context.Context, cl *mcphttp.Client, projectID string) (name string, roots []string, err error) {
	text, err := cl.Call(ctx, "get_project", map[string]any{"id": projectID})
	if err != nil {
		return "", nil, err
	}
	var p struct {
		Name   string `json:"name"`
		Target string `json:"target"`
	}
	if err := json.Unmarshal([]byte(text), &p); err != nil {
		return "", nil, err
	}
	for _, line := range strings.Split(p.Target, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			roots = append(roots, t)
		}
	}
	return p.Name, roots, nil
}

// ssPageAll pages through list_assets for one asset_type + filter until a short/empty
// page or the protection cap. The {list:[...]} envelope has no total, so we stop when
// a page returns fewer than pageSize items.
func (s *Server) ssPageAll(ctx context.Context, cl *mcphttp.Client, ssType string, filter map[string]any, pageSize int) (items []json.RawMessage, truncated bool, err error) {
	for page := 1; ; page++ {
		args := map[string]any{"asset_type": ssType, "pageIndex": page, "pageSize": pageSize}
		if len(filter) > 0 {
			args["filter"] = filter
		}
		text, cerr := cl.Call(ctx, "list_assets", args)
		if cerr != nil {
			return items, truncated, cerr
		}
		var env struct {
			List []json.RawMessage `json:"list"`
		}
		if uerr := json.Unmarshal([]byte(text), &env); uerr != nil {
			return items, truncated, uerr
		}
		if len(env.List) == 0 {
			break
		}
		items = append(items, env.List...)
		if len(items) >= syncMaxPerType {
			items = items[:syncMaxPerType]
			truncated = true
			break
		}
		if len(env.List) < pageSize {
			break
		}
	}
	return items, truncated, nil
}

// ssServiceItem is ScopeSentry's asset payload for asset_type="asset".
// FaviconMMH3 comes from "faviconmmh3"; ScopeSentry's "icon" field is icon content,
// not the mmh3 hash (and is not projected by list_assets).
type ssServiceItem struct {
	Domain      string   `json:"domain"`
	IP          string   `json:"ip"`
	Port        string   `json:"port"`
	Service     string   `json:"service"`
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Status      *int     `json:"status"`
	Products    []string `json:"products"`
	FaviconMMH3 string   `json:"faviconmmh3"`
}

// ssIngest maps one ScopeSentry asset JSON to the ARTEX asset store and upserts it.
// Returns a non-empty error string on failure. synced counts distinct source items
// per type using seen; subdomain IP bindings are collected into ipLinks for a
// single batched UpsertIP per unique IP after all targets finish.
func (s *Server) ssIngest(as *db.AssetStore, assetType string, raw json.RawMessage, synced map[string]int, seen map[string]bool, ipLinks map[string]map[string]bool) string {
	switch assetType {
	case "subdomain":
		var it struct {
			Host  string   `json:"host"`
			Type  string   `json:"type"`
			Value []string `json:"value"`
			IP    []string `json:"ip"`
		}
		if err := json.Unmarshal(raw, &it); err != nil {
			return "subdomain 解析失败: " + err.Error()
		}
		if it.Host == "" {
			return ""
		}
		if _, err := as.UpsertSubdomain(db.UpsertSubdomainReq{Domain: it.Host, RecordType: it.Type, RecordValue: it.Value}); err != nil {
			return "subdomain " + it.Host + ": " + err.Error()
		}
		key := strings.ToLower(it.Host)
		if !seen[key] {
			seen[key] = true
			synced["subdomain"]++
		}
		for _, ip := range it.IP {
			ip = strings.TrimSpace(ip)
			if ip != "" {
				if ipLinks[ip] == nil {
					ipLinks[ip] = map[string]bool{}
				}
				ipLinks[ip][it.Host] = true
			}
		}
	case "app":
		var it struct {
			Name        string `json:"name"`
			Category    string `json:"category"`
			Description string `json:"description"`
			ICP         string `json:"icp"`
		}
		if err := json.Unmarshal(raw, &it); err != nil {
			return "app 解析失败: " + err.Error()
		}
		if it.Name == "" {
			return ""
		}
		if _, err := as.UpsertApp(db.UpsertAppReq{Name: it.Name, Category: it.Category, Description: it.Description, ICP: it.ICP}); err != nil {
			return "app " + it.Name + ": " + err.Error()
		}
		if !seen[it.Name] {
			seen[it.Name] = true
			synced["app"]++
		}
	case "service":
		var it ssServiceItem
		if err := json.Unmarshal(raw, &it); err != nil {
			return "service 解析失败: " + err.Error()
		}
		if it.Service == "http" || it.URL != "" {
			if it.URL == "" {
				return ""
			}
			if _, err := as.UpsertHTTPService(db.UpsertHTTPServiceReq{
				URL: it.URL, Technologies: it.Products, StatusCode: it.Status,
				PageTitle: it.Title, FaviconMMH3: it.FaviconMMH3, IP: it.IP,
			}); err != nil {
				return "service " + it.URL + ": " + err.Error()
			}
			key := "http:" + strings.ToLower(it.URL)
			if !seen[key] {
				seen[key] = true
				synced["service"]++
			}
		} else {
			port, _ := strconv.Atoi(it.Port)
			if _, err := as.UpsertOtherService(db.UpsertOtherServiceReq{
				Domain: it.Domain, IP: it.IP, Port: port, ServiceName: it.Service,
			}); err != nil {
				return "service " + it.IP + ":" + it.Port + ": " + err.Error()
			}
			key := fmt.Sprintf("other:%s|%s|%d|%s", it.Domain, it.IP, port, strings.ToLower(it.Service))
			if !seen[key] {
				seen[key] = true
				synced["service"]++
			}
		}
	}
	return ""
}

// queryInt reads an int query param with a default fallback.
func queryInt(r *http.Request, key string, def int) int {
	if v := r.URL.Query().Get(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// ---------- POST /api/sync/scopesentry/connect ----------
// Connects ARTEX to an already-running local ScopeSentry instance (or directly
// applies a given API key) without running docker compose.

func (s *Server) ssSaveAndEnableDatasource(ctx context.Context, pg *db.DB, mcpURL, apiKey string) (int64, error) {
	m, err := s.findMCPByName(scopeSentryMCPName)
	if err != nil {
		return 0, err
	}
	if m == nil {
		m = &db.MCPServer{Name: scopeSentryMCPName, Transport: "http", Env: json.RawMessage(`{"X-API-Key":""}`)}
	}
	if mcpURL != "" {
		m.URL = mcpURL
	}
	if apiKey != "" {
		env, _ := json.Marshal(map[string]string{"X-API-Key": apiKey})
		m.Env = env
	}
	m.Transport = "http"
	m.Enabled = m.URL != "" && envHasValue(m.Env)
	id, err := pg.SaveMCP(m)
	if err != nil {
		return 0, err
	}
	m.ID = id
	if m.Enabled {
		dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		_ = s.discoverAndCacheMCP(dctx, m)
		cancel()
		if err := pg.EnsureScopeSentrySkillVisibility(); err != nil {
			log.Printf("[sync/scopesentry] bind scopesentry skill visibility: %v", err)
		}
	}
	return id, nil
}

func ssBaseReachable(base string) bool {
	base = strings.TrimRight(base, "/")
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get(base + "/")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode < 500
}

func ssExtractPasswordOutput(out string) (string, bool) {
	s := strings.TrimSpace(out)
	if s == "" || len(s) > 128 || strings.ContainsAny(s, " \r\n\t") {
		return "", false
	}
	return s, true
}

// ssReadInitPasswordFile reads ScopeSentry's on-disk PASSWORD file written by
// initdb inside the running container (persists across restarts and log rotation,
// unlike docker logs). User is fixed to "ScopeSentry" by ScopeSentry initdb.
func ssReadInitPasswordFile(ctx context.Context) (string, bool) {
	bin := ssDockerPath()
	if bin == "" {
		return "", false
	}
	script := `for p in /opt/ScopeSentry/PASSWORD /app/PASSWORD ./PASSWORD; do if [ -f "$p" ]; then cat "$p"; exit 0; fi; done; exit 1`
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, bin, "exec", "scope-sentry", "sh", "-c", script).CombinedOutput()
	if err != nil {
		return "", false
	}
	return ssExtractPasswordOutput(string(out))
}

func (s *Server) syncSSConnect(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var body struct {
		URL           string `json:"url"`
		APIKey        string `json:"api_key"`
		AdminUser     string `json:"admin_user"`
		AdminPassword string `json:"admin_password"`
	}
	_ = decode(r, &body)
	body.APIKey = strings.TrimSpace(body.APIKey)
	body.URL = strings.TrimSpace(body.URL)
	body.AdminPassword = strings.TrimSpace(body.AdminPassword)

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	if body.APIKey != "" {
		mcpURL := body.URL
		if mcpURL == "" {
			mcpURL = ssMCPURL
		}
		id, err := s.ssSaveAndEnableDatasource(ctx, pg, mcpURL, body.APIKey)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "id": id, "enabled": true, "mode": "api_key"})
		return
	}

	mcpURL := ssMCPURL
	base := ssServiceURL
	if body.URL != "" {
		mcpURL = strings.TrimRight(body.URL, "/")
		base = strings.TrimRight(strings.TrimSuffix(mcpURL, "/mcp"), "/")
	}
	if !ssBaseReachable(base) {
		writeErr(w, 400, "未检测到 ScopeSentry 服务在 "+base+" 运行；请先启动已有实例，或在确认本机无实例后使用部署功能")
		return
	}

	user := strings.TrimSpace(body.AdminUser)
	if user == "" {
		user = "ScopeSentry"
	}
	pass := body.AdminPassword
	if pass == "" {
		if p, ok := ssReadInitPasswordFile(ctx); ok {
			pass = p
		} else if bin := ssDockerPath(); bin != "" {
			lctx, lcancel := context.WithTimeout(ctx, 10*time.Second)
			logs, lerr := exec.CommandContext(lctx, bin, "logs", "scope-sentry").CombinedOutput()
			lcancel()
			if lerr == nil {
				_, lp, ok := ssParseInitPassword(string(logs))
				if ok {
					pass = lp
				}
			}
		}
	}
	if pass == "" {
		writeErr(w, 409, "已检测到本机 ScopeSentry 正在运行，但未找到初始口令文件（可能改过密码）。请直接粘贴 API Key，或填写管理员密码后点「一键连接」。")
		return
	}
	token, err := ssLogin(ctx, base, user, pass)
	if err != nil {
		writeErr(w, 400, "登录 ScopeSentry 失败："+err.Error()+"（若密码已改，请填写当前管理员密码或粘贴 API Key）")
		return
	}
	key, err := ssCreateAPIKey(ctx, base, token, ssAPIKeyName)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	id, err := s.ssSaveAndEnableDatasource(ctx, pg, mcpURL, key)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "id": id, "enabled": true, "mode": "existing_instance"})
}
