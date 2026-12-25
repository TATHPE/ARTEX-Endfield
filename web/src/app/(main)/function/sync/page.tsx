"use client";

import * as React from "react";

import {
  AlertCircleIcon,
  CheckCircle2Icon,
  DownloadIcon,
  ExternalLinkIcon,
  PlugZapIcon,
  RefreshCwIcon,
  SearchIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { api } from "@/lib/api";
import type { SSProject, SSTask } from "@/lib/types";

type SSStatus = {
  exists: boolean;
  configured: boolean;
  enabled: boolean;
  reachable: boolean;
  url?: string;
  tools: string[];
};

type SSDeployStatus = {
  state: string;
  message: string;
  log: string[];
  compose_dir: string;
  compose: boolean;
  docker: boolean;
  docker_binary: boolean;
  daemon: boolean;
  install_hint: string;
  manual_command: string;
  service_ready: boolean;
};

type Dimension = "project" | "task";

const ASSET_TYPES: { key: string; label: string }[] = [
  { key: "subdomain", label: "子域名" },
  { key: "service", label: "服务" },
  { key: "app", label: "App" },
];

export default function AssetSyncPage() {
  return (
    <div className="p-4 md:p-6">
      <div className="mb-4">
        <h1 className="font-semibold text-xl">资产同步</h1>
        <p className="text-muted-foreground text-sm">从外部数据源同步资产入库</p>
      </div>
      <Tabs defaultValue="scopesentry">
        <TabsList>
          <TabsTrigger value="scopesentry">ScopeSentry</TabsTrigger>
        </TabsList>
        <TabsContent value="scopesentry" className="mt-4">
          <ScopeSentryPanel />
        </TabsContent>
      </Tabs>
    </div>
  );
}

function ScopeSentryPanel() {
  const [status, setStatus] = React.useState<SSStatus | null>(null);
  const [loadingStatus, setLoadingStatus] = React.useState(true);
  const [deploy, setDeploy] = React.useState<SSDeployStatus | null>(null);
  const [deploying, setDeploying] = React.useState(false);

  const loadStatus = React.useCallback(() => {
    setLoadingStatus(true);
    api
      .ssStatus()
      .then(setStatus)
      .catch((e) => toast.error(`读取数据源状态失败：${e.message}`))
      .finally(() => setLoadingStatus(false));
  }, []);

  React.useEffect(() => {
    loadStatus();
  }, [loadStatus]);

  // 部署进度轮询（拉镜像可能要几分钟，所以部署是异步的）。
  React.useEffect(() => {
    let stop = false;
    const tick = async () => {
      try {
        const d = await api.ssDeployStatus();
        if (!stop) setDeploy(d);
        if (d.state === "done") loadStatus();
      } catch {
        /* 轮询失败不打扰用户 */
      }
    };
    void tick();
    const timer = setInterval(tick, 2500);
    return () => {
      stop = true;
      clearInterval(timer);
    };
  }, [loadStatus]);

  const startDeploy = async () => {
    setDeploying(true);
    try {
      await api.ssDeploy();
      toast.success("已开始部署 ScopeSentry（首次需下载镜像，请稍候）");
    } catch (e) {
      toast.error(`部署启动失败：${(e as Error).message}`);
    } finally {
      setDeploying(false);
    }
  };

  const ready = !!status && status.exists && status.configured && status.enabled;

  return (
    <div className="space-y-4">
      <ScopeSentryEntryCard status={status} deploy={deploy} onChanged={loadStatus} />
      <DataSourceCard status={status} loading={loadingStatus} onChanged={loadStatus} />
      {ready ? (
        <SyncWorkbench />
      ) : (
        <>
          {!deploy?.service_ready ? <ScopeSentryDeployCard deploy={deploy} busy={deploying} onDeploy={startDeploy} /> : null}
          <Card>
            <CardContent className="py-8 text-center text-muted-foreground text-sm">
              {deploy?.service_ready
                ? "检测到本机 ScopeSentry 正在运行，请在上方点「一键连接已有 ScopeSentry」（或粘贴 API Key 保存）后在此选择项目 / 任务进行同步。"
                : "数据源就绪后即可选择项目 / 任务进行同步，或点上方「打开 ScopeSentry 控制台」去网页操作。"}
            </CardContent>
          </Card>
        </>
      )}
    </div>
  );
}

const SCOPE_SENTRY_CONSOLE_URL = "http://127.0.0.1:8082";

function ScopeSentryEntryCard({
  status,
  deploy,
  onChanged,
}: {
  status: SSStatus | null;
  deploy: SSDeployStatus | null;
  onChanged: () => void;
}) {
  const [busy, setBusy] = React.useState(false);
  const [adminPassword, setAdminPassword] = React.useState("");
  const serviceRunning = !!deploy?.service_ready;
  const mcpReady = !!status?.reachable;

  const connectExisting = async () => {
    setBusy(true);
    try {
      await api.ssConnect({ admin_password: adminPassword.trim() || undefined });
      toast.success("已连接本机 ScopeSentry，同步工作台与 AI 工具已就绪");
      setAdminPassword("");
      onChanged();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const toolCount = status ? status.tools.length : 0;
  let bodyContent: React.ReactNode;
  if (mcpReady) {
    bodyContent = (
      <p>
        已连接到本机 ScopeSentry（{SCOPE_SENTRY_CONSOLE_URL}）：下方可直接同步项目/任务资产；在 AI 对话或任务中也可让 worker / pentest
        加载 scopesentry 技能调用 17 个测绘工具。需要完整项目/扫描/插件管理时点「打开 ScopeSentry 控制台」，会在系统浏览器打开它的原生网页。
      </p>
    );
  } else if (serviceRunning) {
    bodyContent = (
      <div className="space-y-2">
        <p>
          已检测到本机 ScopeSentry 正在运行（{SCOPE_SENTRY_CONSOLE_URL}），但 ARTEX 尚未连上。点「一键连接已有 ScopeSentry」会自动读取初始口令创建 API
          Key（不重建容器、不动数据）；也可以直接打开网页控制台操作。
        </p>
        <div className="flex max-w-md items-center gap-2">
          <Input
            type="password"
            value={adminPassword}
            onChange={(e) => setAdminPassword(e.target.value)}
            placeholder="可选：管理员密码（改过初始密码时填，然后再点一键连接）"
          />
        </div>
      </div>
    );
  } else {
    bodyContent = (
      <p>
        未检测到 {SCOPE_SENTRY_CONSOLE_URL} 上有 ScopeSentry 在运行。若你已在别处部署，可在下方数据源卡填入 MCP 地址和 API
        Key；若本机尚未部署，可使用下方「一键部署 ScopeSentry」。
      </p>
    );
  }

  return (
    <Card>
      <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2">
        <CardTitle className="flex flex-wrap items-center gap-2 text-base">
          <span>ScopeSentry 使用入口</span>
          {serviceRunning ? <Badge variant="secondary">本机服务运行中</Badge> : <Badge>未检测到本机服务</Badge>}
          {mcpReady ? <Badge>已连接 MCP · {toolCount} 工具</Badge> : <Badge variant="secondary">未连接 MCP</Badge>}
        </CardTitle>
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="outline" size="sm" onClick={() => window.open(SCOPE_SENTRY_CONSOLE_URL, "_blank", "noopener")}>
            <ExternalLinkIcon className="size-4" /> 打开 ScopeSentry 控制台
          </Button>
          {serviceRunning && !mcpReady ? (
            <Button size="sm" onClick={connectExisting} disabled={busy}>
              <PlugZapIcon className="size-4" /> {busy ? "连接中…" : "一键连接已有 ScopeSentry"}
            </Button>
          ) : null}
        </div>
      </CardHeader>
      <CardContent className="space-y-2 text-muted-foreground text-xs">{bodyContent}</CardContent>
    </Card>
  );
}

// ── 一键部署 ScopeSentry ──────────────────────────────────────────────────────
function ScopeSentryDeployCard({
  deploy,
  busy,
  onDeploy,
}: {
  deploy: SSDeployStatus | null;
  busy: boolean;
  onDeploy: () => void;
}) {
  if (!deploy) return null;
  const running = deploy.state === "running";

  if (!deploy.compose) {
    return (
      <Card>
        <CardHeader>
          <CardTitle className="text-base">部署 ScopeSentry</CardTitle>
        </CardHeader>
        <CardContent className="space-y-2 text-sm text-muted-foreground">
          <p>当前安装包里没有 ScopeSentry 的部署包（{deploy.compose_dir}）。</p>
          <p>可按文档手工部署：{deploy.install_hint}</p>
        </CardContent>
      </Card>
    );
  }

  return (
    <Card>
      <CardHeader className="flex flex-row items-center justify-between">
        <CardTitle className="text-base">部署 ScopeSentry</CardTitle>
        {running ? <Badge variant="secondary">部署中…</Badge> : null}
      </CardHeader>
      <CardContent className="space-y-3">
        {!deploy.docker_binary ? (
          <p className="text-amber-600 text-sm dark:text-amber-500">
            未检测到 Docker。请先安装并启动 Docker Desktop，然后回到这里点「一键部署」。
          </p>
        ) : null}
        {deploy.docker_binary && !deploy.daemon ? (
          <div className="space-y-2">
            <p className="text-amber-600 text-sm dark:text-amber-500">
              检测到 Docker，但当前进程连不上 Docker 守护进程（权限或会话限制）。
              请在终端执行下面的命令完成部署，再回到这里粘贴 API Key：
            </p>
            <pre className="overflow-auto rounded-md bg-muted p-2 font-mono text-xs">{deploy.manual_command}</pre>
          </div>
        ) : null}
        {deploy.state === "done" ? (
          <p className="text-emerald-600 text-sm dark:text-emerald-500">{deploy.message}</p>
        ) : null}
        {deploy.state === "failed" ? (
          <p className="text-destructive text-sm dark:text-red-400">{deploy.message}</p>
        ) : null}
        <div className="flex items-center gap-2">
          <Button onClick={onDeploy} disabled={busy || running || !deploy.docker}>
            {running ? "部署中…" : "一键部署 ScopeSentry"}
          </Button>
          <span className="text-muted-foreground text-xs">
            首次部署需下载镜像；口令随机生成并只存在本机，不会随安装包分发。
          </span>
        </div>
        {deploy.log.length > 0 ? (
          <pre className="max-h-48 overflow-auto rounded-md bg-muted p-2 font-mono text-xs">
            {deploy.log.join("\n")}
          </pre>
        ) : null}
      </CardContent>
    </Card>
  );
}

// ── 数据源状态卡 ─────────────────────────────────────────────────────────────

function DataSourceCard({
  status,
  loading,
  onChanged,
}: {
  status: SSStatus | null;
  loading: boolean;
  onChanged: () => void;
}) {
  const [url, setUrl] = React.useState("");
  const [apiKey, setApiKey] = React.useState("");
  const [busy, setBusy] = React.useState(false);

  React.useEffect(() => {
    if (status?.url) setUrl(status.url);
  }, [status?.url]);

  const create = async () => {
    setBusy(true);
    try {
      await api.ssDatasource({});
      toast.success("已创建 ScopeSentry 数据源，请填写地址与密钥");
      onChanged();
    } catch (e) {
      toast.error(`创建失败：${(e as Error).message}`);
    } finally {
      setBusy(false);
    }
  };

  const save = async () => {
    if (!url.trim()) return toast.error("请填写 MCP 地址");
    setBusy(true);
    try {
      const r = await api.ssDatasource({ url: url.trim(), api_key: apiKey.trim() });
      toast.success(r.enabled ? "已保存并启用数据源" : "已保存（尚未满足启用条件）");
      setApiKey("");
      onChanged();
    } catch (e) {
      toast.error(`保存失败：${(e as Error).message}`);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Card>
      <CardHeader className="flex flex-row items-center justify-between">
        <CardTitle className="flex items-center gap-2 text-base">
          <PlugZapIcon className="size-4" /> 数据源状态
          <StatusBadge status={status} loading={loading} />
        </CardTitle>
        <Button variant="ghost" size="sm" onClick={onChanged} disabled={loading}>
          <RefreshCwIcon className={loading ? "size-4 animate-spin" : "size-4"} /> 刷新
        </Button>
      </CardHeader>
      <CardContent className="space-y-3">
        {!status?.exists ? (
          <div className="flex items-center justify-between gap-4">
            <p className="text-muted-foreground text-sm">
              尚未创建 ScopeSentry 数据源。创建后会新增一个占位 MCP（地址/密钥为空、未启用）。
            </p>
            <Button onClick={create} disabled={busy}>
              创建数据源
            </Button>
          </div>
        ) : (
          <>
            {!status.configured && (
              <p className="text-amber-600 text-sm dark:text-amber-500">
                数据源已创建但未配置，请填写 API Key 后启用（MCP 地址默认指向本机 ScopeSentry，可按实际部署修改）。
              </p>
            )}
            {status.configured && !status.enabled && (
              <p className="text-amber-600 text-sm dark:text-amber-500">数据源已配置但未启用，保存后将自动启用。</p>
            )}
            {status.configured && status.enabled && !status.reachable && (
              <p className="text-destructive text-sm dark:text-red-400">
                已启用但连不上 ScopeSentry（{status.url}）。请确认服务已启动（本机：docker compose
                -f single-host-deployment.yml up -d），或核对地址与 API Key。
              </p>
            )}
            <div className="grid gap-3 md:grid-cols-2">
              <div className="space-y-1.5">
                <Label>MCP 地址</Label>
                <Input placeholder="http://<主机>:8082/mcp" value={url} onChange={(e) => setUrl(e.target.value)} />
              </div>
              <div className="space-y-1.5">
                <Label>API Key（X-API-Key，留空保留原值）</Label>
                <Input
                  type="password"
                  placeholder="ssk_..."
                  value={apiKey}
                  onChange={(e) => setApiKey(e.target.value)}
                />
              </div>
            </div>
            <div className="flex items-center gap-2">
              <Button onClick={save} disabled={busy}>
                保存并启用
              </Button>
              {status.enabled && status.tools.length > 0 && (
                <span className="text-muted-foreground text-xs">已发现 {status.tools.length} 个工具</span>
              )}
            </div>
          </>
        )}
      </CardContent>
    </Card>
  );
}

function StatusBadge({ status, loading }: { status: SSStatus | null; loading: boolean }) {
  if (loading || !status) return <Badge variant="secondary">检测中…</Badge>;
  if (!status.exists) return <Badge variant="destructive">未创建</Badge>;
  if (!status.configured) return <Badge variant="outline">未配置</Badge>;
  if (!status.enabled) return <Badge variant="outline">未启用</Badge>;
  if (status.reachable)
    return (
      <Badge className="bg-emerald-600 hover:bg-emerald-600">
        <CheckCircle2Icon className="mr-1 size-3" /> 已连接
      </Badge>
    );
  return (
    <Badge variant="destructive">
      <AlertCircleIcon className="mr-1 size-3" /> 不可达
    </Badge>
  );
}

// ── 同步工作区（项目 / 任务维度）────────────────────────────────────────────────

function SyncWorkbench() {
  const [dimension, setDimension] = React.useState<Dimension>("project");
  const [assetTypes, setAssetTypes] = React.useState<Record<string, boolean>>({
    subdomain: true,
    service: true,
    app: true,
  });
  const [createCompany, setCreateCompany] = React.useState(true);

  const [projects, setProjects] = React.useState<SSProject[]>([]);
  const [tasks, setTasks] = React.useState<SSTask[]>([]);
  const [loading, setLoading] = React.useState(false);
  const [search, setSearch] = React.useState("");
  const [page, setPage] = React.useState(1);
  const [selected, setSelected] = React.useState<Set<string>>(new Set());

  const [syncing, setSyncing] = React.useState(false);
  const [result, setResult] = React.useState<Awaited<ReturnType<typeof api.ssSync>> | null>(null);

  const load = React.useCallback(() => {
    setLoading(true);
    setSelected(new Set());
    const fn =
      dimension === "project"
        ? api.ssProjects(page, 50, search).then((r) => setProjects(r.projects))
        : api.ssTasks(page, 50, search).then(setTasks);
    fn.catch((e) => toast.error(`加载列表失败：${e.message}`)).finally(() => setLoading(false));
  }, [dimension, page, search]);

  React.useEffect(() => {
    load();
  }, [load]);

  const rows = dimension === "project" ? projects : tasks;
  const idOf = (row: SSProject | SSTask) => (dimension === "project" ? (row as SSProject).id : (row as SSTask).name);

  const toggle = (id: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };
  const toggleAll = () => {
    setSelected((prev) => (prev.size === rows.length ? new Set() : new Set(rows.map(idOf))));
  };

  const chosenTypes = ASSET_TYPES.filter((t) => assetTypes[t.key]).map((t) => t.key);

  const runSync = async () => {
    if (selected.size === 0) return toast.error(`请至少选择一个${dimension === "project" ? "项目" : "任务"}`);
    if (chosenTypes.length === 0) return toast.error("请至少选择一种资产类型");
    setSyncing(true);
    setResult(null);
    try {
      const r = await api.ssSync({
        dimension,
        targets: [...selected],
        asset_types: chosenTypes,
        create_company: dimension === "project" ? createCompany : false,
      });
      setResult(r);
      const s = r.synced ?? {};
      toast.success(
        `同步完成（含更新合并）：子域 ${s.subdomain ?? 0}、服务 ${s.service ?? 0}、App ${s.app ?? 0}，关联 IP ${s.ip ?? 0}`,
      );
    } catch (e) {
      toast.error(`同步失败：${(e as Error).message}`);
    } finally {
      setSyncing(false);
    }
  };

  const renderRows = () => {
    if (loading) {
      return (
        <TableRow>
          <TableCell colSpan={4} className="py-8 text-center text-muted-foreground text-sm">
            加载中…
          </TableCell>
        </TableRow>
      );
    }
    if (rows.length === 0) {
      return (
        <TableRow>
          <TableCell colSpan={4} className="py-8 text-center text-muted-foreground text-sm">
            无数据
          </TableCell>
        </TableRow>
      );
    }
    if (dimension === "project") {
      return projects.map((p) => (
        <TableRow key={p.id} className="cursor-pointer" onClick={() => toggle(p.id)}>
          <TableCell onClick={(e) => e.stopPropagation()}>
            <Checkbox checked={selected.has(p.id)} onCheckedChange={() => toggle(p.id)} />
          </TableCell>
          <TableCell className="font-medium">{p.name}</TableCell>
          <TableCell>{p.tag ? <Badge variant="secondary">{p.tag}</Badge> : "—"}</TableCell>
          <TableCell className="text-right">{p.AssetCount ?? 0}</TableCell>
        </TableRow>
      ));
    }
    return tasks.map((t) => (
      <TableRow key={t.id} className="cursor-pointer" onClick={() => toggle(t.name)}>
        <TableCell onClick={(e) => e.stopPropagation()}>
          <Checkbox checked={selected.has(t.name)} onCheckedChange={() => toggle(t.name)} />
        </TableCell>
        <TableCell className="font-medium">{t.name}</TableCell>
        <TableCell>
          <Badge variant={t.progress === 100 ? "secondary" : "outline"}>
            {t.progress != null ? `${t.progress}%` : "—"}
          </Badge>
        </TableCell>
        <TableCell className="text-muted-foreground text-xs">{t.endTime || t.creatTime || "—"}</TableCell>
      </TableRow>
    ));
  };

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-base">选择数据同步</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        {/* 维度切换 */}
        <Tabs
          value={dimension}
          onValueChange={(v) => {
            setDimension(v as Dimension);
            setPage(1);
          }}
        >
          <TabsList>
            <TabsTrigger value="project">项目维度</TabsTrigger>
            <TabsTrigger value="task">任务维度</TabsTrigger>
          </TabsList>
        </Tabs>

        {/* 资产类型 + 选项 */}
        <div className="flex flex-wrap items-center gap-4">
          <span className="font-medium text-sm">同步资产：</span>
          {ASSET_TYPES.map((t) => (
            <label key={t.key} htmlFor={`at-${t.key}`} className="flex items-center gap-1.5 text-sm">
              <Checkbox
                id={`at-${t.key}`}
                checked={!!assetTypes[t.key]}
                onCheckedChange={(c) => setAssetTypes((prev) => ({ ...prev, [t.key]: !!c }))}
              />
              {t.label}
            </label>
          ))}
          {dimension === "project" && (
            <label htmlFor="create-company" className="flex items-center gap-1.5 text-sm">
              <Checkbox id="create-company" checked={createCompany} onCheckedChange={(c) => setCreateCompany(!!c)} />
              按项目建立企业并写入资产范围
            </label>
          )}
        </div>

        {/* 搜索 + 操作 */}
        <div className="flex items-center gap-2">
          <div className="relative max-w-xs flex-1">
            <SearchIcon className="absolute top-1/2 left-2 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              className="pl-8"
              placeholder={dimension === "project" ? "搜索项目名" : "搜索任务名"}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  setPage(1);
                  load();
                }
              }}
            />
          </div>
          <Button variant="outline" size="sm" onClick={load} disabled={loading}>
            <RefreshCwIcon className={loading ? "size-4 animate-spin" : "size-4"} />
          </Button>
          <div className="flex-1" />
          <span className="text-muted-foreground text-xs">已选 {selected.size}</span>
          <Button onClick={runSync} disabled={syncing || selected.size === 0}>
            <DownloadIcon className={syncing ? "size-4 animate-pulse" : "size-4"} /> 同步选中
          </Button>
        </div>

        {/* 列表 */}
        <div className="rounded-md border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead className="w-10">
                  <Checkbox checked={rows.length > 0 && selected.size === rows.length} onCheckedChange={toggleAll} />
                </TableHead>
                <TableHead>{dimension === "project" ? "项目名" : "任务名"}</TableHead>
                {dimension === "project" ? (
                  <>
                    <TableHead>标签</TableHead>
                    <TableHead className="text-right">资产数</TableHead>
                  </>
                ) : (
                  <>
                    <TableHead>状态</TableHead>
                    <TableHead>时间</TableHead>
                  </>
                )}
              </TableRow>
            </TableHeader>
            <TableBody>{renderRows()}</TableBody>
          </Table>
        </div>

        {/* 分页 */}
        <div className="flex items-center justify-end gap-2">
          <Button variant="outline" size="sm" disabled={page <= 1 || loading} onClick={() => setPage((p) => p - 1)}>
            上一页
          </Button>
          <span className="text-muted-foreground text-xs">第 {page} 页</span>
          <Button
            variant="outline"
            size="sm"
            disabled={rows.length < 50 || loading}
            onClick={() => setPage((p) => p + 1)}
          >
            下一页
          </Button>
        </div>

        {/* 结果 */}
        {result && <SyncResult result={result} />}
      </CardContent>
    </Card>
  );
}

function SyncResult({ result }: { result: Awaited<ReturnType<typeof api.ssSync>> }) {
  const synced = result.synced ?? {};
  const labels: Record<string, string> = { subdomain: "子域名", service: "服务", app: "App", ip: "关联 IP" };
  return (
    <div className="space-y-2 rounded-md border bg-muted/40 p-3 text-sm">
      <div className="flex flex-wrap gap-3">
        {Object.entries(synced).map(([k, v]) => (
          <Badge key={k} variant="secondary">
            {labels[k] ?? k}: {v}
          </Badge>
        ))}
      </div>
      <p className="text-muted-foreground text-xs">计数为本次处理的不同条目（已存在的资产按合并更新计入，非净新增行数）。</p>
      {result.companies && result.companies.length > 0 && (
        <p className="text-muted-foreground">新建/更新企业：{result.companies.join("、")}</p>
      )}
      {result.warnings && result.warnings.length > 0 && (
        <ul className="list-inside list-disc text-amber-600 dark:text-amber-500">
          {result.warnings.map((wm) => (
            <li key={wm}>{wm}</li>
          ))}
        </ul>
      )}
      {result.errors && result.errors.length > 0 && (
        <ul className="list-inside list-disc text-destructive">
          {result.errors.slice(0, 20).map((em) => (
            <li key={em}>{em}</li>
          ))}
          {result.errors.length > 20 && <li>…共 {result.errors.length} 条错误</li>}
        </ul>
      )}
    </div>
  );
}
