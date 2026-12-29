import { useEffect, useRef, useState } from "react";
import { Check, Download, Eye, EyeOff, Film, FolderOpen, Link2, Minus, Play, RefreshCw, Settings2, ShieldCheck, Square, Trash2, UserRound, X } from "lucide-react";

const connections = { api: "外部 API", bridge: "云桥账号", official: "官方账号" };
const autoModel = "yunqiao-auto";
const emptyCloud = { loggedIn: false, providers: [], usage: [] };
const backend = () => window.go?.main?.BridgeApp;
const activeUpdateStages = ["checking", "downloading", "verifying", "installing", "restarting"];
const idleUpdate = { stage: "idle", percent: 0, message: "", latest: "", notes: "" };
const emptyUpdateInfo = { current: "", latest: "", minVersion: "", available: false, forced: false, notes: "", forceMessage: "", downloadURL: "" };
const emptyVideoRuntime = { installed: false, installing: false, state: "not_installed", progress: 0, stage: "idle", message: "尚未安装本地视频渲染组件（按需下载，不占启动器本体体积）。", pythonVersion: "", ffmpegVersion: "", packages: {}, installDir: "", diskUsageMB: 0, pathSynced: false, error: "" };
// The 云桥账号 login stays implemented but is hidden from the connection picker.
const hiddenConnections = ["bridge"];
const lowBalance = 2;
const usageRefreshMs = 5 * 60 * 1000;
const money = (value, unit = "USD") => (unit === "USD" ? "$" : "") + Number(value || 0).toFixed(2) + (unit === "USD" ? "" : " " + unit);
const tokenCount = (value) => value >= 1e8 ? (value / 1e8).toFixed(2) + " 亿" : value >= 1e4 ? Math.round(value / 1e4) + " 万" : String(value || 0);
const clockTime = (ms) => new Date(ms).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" });

function lastDays(daily, count) {
  const byDate = Object.fromEntries((daily || []).map((day) => [day.date, day]));
  const today = new Date();
  return Array.from({ length: count }, (_, index) => {
    const date = new Date(today.getFullYear(), today.getMonth(), today.getDate() - count + 1 + index);
    const key = date.getFullYear() + "-" + String(date.getMonth() + 1).padStart(2, "0") + "-" + String(date.getDate()).padStart(2, "0");
    const hit = byDate[key];
    return { key, label: date.getMonth() + 1 + "/" + date.getDate(), cost: hit?.cost || 0, requests: hit?.requests || 0 };
  });
}

function UsageDetail({ usage, onClose }) {
  const [hover, setHover] = useState(null);
  const days = lastDays(usage.daily, 30);
  const peakCost = Math.max(0, ...days.map((day) => day.cost));
  const scale = peakCost * 1.15 || 1;
  const recentCost = days.reduce((sum, day) => sum + day.cost, 0);
  const models = usage.models || [];
  const topCost = Math.max(0, ...models.map((item) => item.cost)) || 1;
  const modelTotal = models.reduce((sum, item) => sum + item.cost, 0) || 1;
  return <div className="modal-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget) onClose(); }}>
    <section className="usage-modal" role="dialog" aria-modal="true" aria-labelledby="usage-heading">
      <div className="modal-heading"><h2 id="usage-heading">用量明细</h2><button className="icon-button" aria-label="关闭明细" onClick={onClose}><X size={20} /></button></div>
      <div className="usage-tiles">
        <div><span>账户余额</span><strong>{usage.hasBalance ? money(usage.balance, usage.unit) : "—"}</strong><small>{usage.plan || "当前 API Key"}</small></div>
        <div><span>今日消耗</span><strong>{money(usage.todayCost, usage.unit)}</strong><small>{usage.todayRequests} 次请求</small></div>
        <div><span>近 30 天</span><strong>{money(recentCost, usage.unit)}</strong><small>{days.reduce((sum, day) => sum + day.requests, 0)} 次请求</small></div>
        <div><span>累计消耗</span><strong>{money(usage.totalCost, usage.unit)}</strong><small>{usage.totalRequests} 次 · {tokenCount(usage.totalTokens)} tokens</small></div>
      </div>
      <div className="usage-block"><div className="usage-block-head"><strong>每日消耗</strong><span>近 30 天</span><em>最高 {money(peakCost, usage.unit)}</em></div>
        <div className="day-chart" role="img" aria-label="近 30 天每日消耗" onMouseLeave={() => setHover(null)}>
          {days.map((day, index) => <div key={day.key} className="day-col" onMouseEnter={() => setHover(index)}><span className="day-bar" style={{ height: day.cost ? Math.max(3, day.cost / scale * 100) + "%" : 0 }} /></div>)}
          {hover !== null && <div className="day-tip" style={{ left: (hover + 0.5) / days.length * 100 + "%" }}><b>{days[hover].label}</b>{money(days[hover].cost, usage.unit)} · {days[hover].requests} 次</div>}
        </div>
        <div className="day-axis"><span>{days[0].label}</span><span>{days[15].label}</span><span>{days[29].label}</span></div>
      </div>
      <div className="usage-block"><div className="usage-block-head"><strong>按模型</strong><span>累计 · 占比</span></div>
        {models.length ? models.map((item) => <div className="model-row" key={item.model}><span className="model-name" title={item.model}>{item.model}</span><span className="model-track"><span style={{ width: Math.max(1, item.cost / topCost * 100) + "%" }} /></span><span className="model-cost">{money(item.cost, usage.unit)}</span><span className="model-share">{(item.cost / modelTotal * 100).toFixed(1)}% · {item.requests} 次</span></div>) : <p className="usage-note">暂无模型用量</p>}
      </div>
      <p className="usage-note">数据来自当前 API Key 的用量接口，每 5 分钟刷新 · 更新于 {clockTime(usage.updatedAt)}</p>
    </section>
  </div>;
}


const benchmarkModes = [
  { id: "compare", label: "原生 vs 中转同屏对比" },
  { id: "relay", label: "仅测中转通道" },
  { id: "native", label: "仅测原生登录" },
];

const reasoningEfforts = [
  { id: "", label: "默认（不指定）" },
  { id: "low", label: "low" },
  { id: "medium", label: "medium" },
  { id: "high", label: "high" },
  { id: "xhigh", label: "xhigh" },
];

function ratingClass(rating) {
  if (rating === "满血") return "full";
  if (rating === "疑似降智") return "suspected";
  return "anomaly";
}

function BenchmarkChannelCard({ channel }) {
  if (!channel) return null;
  const modelsText = (channel.returnedModels || []).length ? channel.returnedModels.join(", ") : "—";
  return <div className="bench-card">
    <div className="bench-card-head">
      <div>
        <strong>{channel.label}</strong>
        <span>请求：{channel.requestedModel}{channel.reasoningEffort ? " · " + channel.reasoningEffort : ""}</span>
      </div>
      <span className={"bench-badge " + ratingClass(channel.rating)}>{channel.rating || "未知"}</span>
    </div>
    <div className="bench-score-row">
      <div className="bench-score"><strong>{channel.score}</strong><span>分（{channel.passedCount}/{channel.totalCount} 通过）</span></div>
      <p className="bench-rating-reason">{channel.ratingReason}</p>
    </div>
    <div className="bench-metrics">
      <div><span>返回模型</span><strong className={channel.modelMismatch ? "warn" : ""} title={modelsText}>{modelsText}</strong></div>
      <div><span>平均思考 Token</span><strong>{channel.hasReasoningTokens ? channel.avgReasoningTokens : "未返回"}</strong></div>
      <div><span>平均首字延迟</span><strong>{channel.avgTtftMs ? channel.avgTtftMs + " ms" : "—"}</strong></div>
      <div><span>平均总耗时</span><strong>{channel.avgTotalMs ? channel.avgTotalMs + " ms" : "—"}</strong></div>
    </div>
    {channel.error && <div className="bench-channel-error">{channel.error}</div>}
    {(channel.questions || []).length > 0 && <div className="bench-q-list">
      {channel.questions.map((item) => <div key={item.id} className={"bench-q-item " + (item.error ? "err" : item.passed ? "pass" : "fail")}>
        <div className="bench-q-head">
          <span className="bench-q-title">{item.title}</span>
          <span className="bench-q-cat">{item.category}</span>
          <span className={"bench-q-tag " + (item.error ? "err" : item.passed ? "pass" : "fail")}>{item.error ? "失败" : item.passed ? "通过" : "未通过"}</span>
        </div>
        <div className="bench-q-meta">
          <span>模型：{item.returnedModel || "—"}{item.modelMismatch ? "（不一致）" : ""}</span>
          <span>思考：{item.hasReasoningTokens ? item.reasoningTokens + " tok" : "未返回"}</span>
          <span>首字：{item.ttftMs ? item.ttftMs + "ms" : "—"}</span>
          <span>总耗时：{item.totalMs ? item.totalMs + "ms" : "—"}</span>
        </div>
        <div className="bench-q-detail">
          {item.error
            ? <span className="bench-q-err-text">{item.error}</span>
            : <><span>预期：<code>{item.expected}</code> · 实际：<code>{item.actual || "(空)"}</code></span><small>{item.reason}</small></>}
        </div>
      </div>)}
    </div>}
  </div>;
}

function BenchmarkModal({ initialModel, onClose }) {
  const [info, setInfo] = useState(null);
  const [loadingInfo, setLoadingInfo] = useState(true);
  const [mode, setMode] = useState("compare");
  const [depth, setDepth] = useState("quick");
  const [selectedModel, setSelectedModel] = useState("");
  const [effort, setEffort] = useState("");
  const [running, setRunning] = useState(false);
  const [progress, setProgress] = useState({ completed: 0, total: 0, message: "" });
  const [result, setResult] = useState(null);
  const [errMsg, setErrMsg] = useState("");

  async function refreshStatus() {
    const app = backend();
    if (!app) {
      setLoadingInfo(false);
      return;
    }
    setLoadingInfo(true);
    try {
      const data = await app.GetBenchmarkStatus();
      setInfo(data);
      const list = (data?.models || []).filter((item) => item && item !== autoModel);
      // Keep the user's current pick on refresh; otherwise prefer the model
      // selected on the main screen (or the saved default) when it is in the
      // synced list, falling back to the first synced model.
      setSelectedModel((prev) => {
        if (prev && list.includes(prev)) return prev;
        const preferred = [initialModel, data?.selectedModel].find((item) => item && item !== autoModel && list.includes(item));
        return preferred || list[0] || "";
      });
    } catch (error) {
      setErrMsg(error?.message || String(error));
    } finally {
      setLoadingInfo(false);
    }
  }

  useEffect(() => {
    void refreshStatus();
    const unsub = window.runtime?.EventsOn?.("bridge:benchmark", (p) => {
      if (!p) return;
      setProgress({ completed: p.completed || 0, total: p.total || 0, message: p.message || "" });
      if (p.running === false) setRunning(false);
    });
    return () => { unsub?.(); };
  }, []);

  async function startTest() {
    const app = backend();
    if (!app) return setErrMsg("客户端服务尚未启动");
    const targetModel = selectedModel.trim();
    if (!models.length) return setErrMsg("尚未获取到模型，请先在主界面获取模型");
    if (!targetModel || !models.includes(targetModel)) return setErrMsg("请从已获取的模型中选择要测试的模型");
    setErrMsg("");
    setResult(null);
    setRunning(true);
    setProgress({ completed: 0, total: 0, message: "正在初始化测试…" });
    try {
      const res = await app.RunBenchmark({
        mode,
        depth,
        model: targetModel,
        reasoningEffort: effort,
      });
      setResult(res);
    } catch (error) {
      setErrMsg(error?.message || String(error));
    } finally {
      setRunning(false);
    }
  }

  async function cancelTest() {
    const app = backend();
    if (!app) return;
    try {
      await app.CancelBenchmark();
      setProgress((prev) => ({ ...prev, message: "正在取消测试…" }));
    } catch (_) { /* ignore */ }
  }

  const pct = progress.total > 0 ? Math.min(100, Math.round(progress.completed * 100 / progress.total)) : 0;
  const models = (info?.models || []).filter((item) => item && item !== autoModel);
  const noModels = !loadingInfo && models.length === 0;
  const canStart = models.length > 0 && models.includes(selectedModel);

  return <div className="modal-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget && !running) onClose(); }}>
    <section className="bench-modal" role="dialog" aria-modal="true" aria-labelledby="bench-heading">
      <div className="modal-heading">
        <div>
          <h2 id="bench-heading">GPT 降智 / 智力测试</h2>
          <p className="bench-subtitle">使用统一题目直连上游接口实测模型身份、思考深度与推理表现，不修改 Codex 配置</p>
        </div>
        <button className="icon-button" aria-label="关闭测试窗口" onClick={() => { if (running) void cancelTest(); onClose(); }}><X size={20} /></button>
      </div>

      <div className="bench-status-bar">
        <div className={"bench-pill " + (info?.relayReady ? "ok" : "warn")}>
          <span className="status-dot" />
          <strong>中转通道：</strong>
          <span>{loadingInfo ? "检测中…" : (info?.relayMessage || "未就绪")}</span>
        </div>
        <div className={"bench-pill " + (info?.native?.ready ? "ok" : "warn")}>
          <span className="status-dot" />
          <strong>原生登录：</strong>
          <span>{loadingInfo ? "检测中…" : (info?.native?.message || "未检测到原生令牌")}</span>
        </div>
        <button type="button" className="text-button" onClick={refreshStatus} disabled={running || loadingInfo}>刷新状态</button>
      </div>

      <div className="bench-controls">
        <div className="bench-field">
          <label>测试通道</label>
          <div className="bench-seg" role="group" aria-label="测试通道">
            {benchmarkModes.map((item) => <button key={item.id} type="button" className={mode === item.id ? "selected" : ""} disabled={running} onClick={() => setMode(item.id)}>{item.label}</button>)}
          </div>
        </div>
        <div className="bench-field">
          <label>题目深度</label>
          <div className="bench-seg" role="group" aria-label="题目深度">
            <button type="button" className={depth === "quick" ? "selected" : ""} disabled={running} onClick={() => setDepth("quick")}>快速模式（{info?.quickQuestions || 3} 题）</button>
            <button type="button" className={depth === "full" ? "selected" : ""} disabled={running} onClick={() => setDepth("full")}>完整模式（{info?.fullQuestions || 7} 题）</button>
          </div>
        </div>
        <div className="bench-field">
          <label htmlFor="bench-model-select">目标模型（从已获取的模型中选择）</label>
          <select id="bench-model-select" value={models.includes(selectedModel) ? selectedModel : ""} disabled={running || models.length === 0} onChange={(e) => setSelectedModel(e.target.value)}>
            {models.length === 0 && <option value="">{loadingInfo ? "正在读取模型…" : "暂无已获取的模型"}</option>}
            {models.map((item) => <option key={item} value={item}>{item}</option>)}
          </select>
          {noModels
            ? <small className="bench-model-hint warn">尚未获取到模型，请先在主界面点击保存并获取模型，再回到这里刷新状态。</small>
            : <small className="bench-model-hint">{mode === "native" ? "原生登录没有单独的模型列表，这里列出启动器已获取的中转模型。" : mode === "compare" ? "同屏对比时，原生与中转两个通道使用同一个模型。" : "列表与同步到 Codex 的模型一致（不含智能路由 yunqiao-auto）。"}</small>}
        </div>
        <div className="bench-field">
          <label htmlFor="bench-effort-select">推理强度（reasoning.effort）</label>
          <select id="bench-effort-select" value={effort} disabled={running} onChange={(e) => setEffort(e.target.value)}>
            {reasoningEfforts.map((item) => <option key={item.id} value={item.id}>{item.label}</option>)}
          </select>
        </div>
      </div>

      <div className="bench-actions">
        {!running
          ? <button type="button" className="save-button" onClick={startTest} disabled={!canStart}>开始测试</button>
          : <button type="button" className="bench-cancel-btn" onClick={cancelTest}>取消测试</button>}
        {running && <div className="bench-progress">
          <div className="bench-progress-head"><span>{progress.message || "正在测试…"}</span><span>{progress.total ? progress.completed + "/" + progress.total : ""}</span></div>
          <div className="update-progress"><span style={{ width: Math.max(5, pct) + "%" }} /></div>
        </div>}
      </div>

      {errMsg && <div className="bench-channel-error">{errMsg}</div>}

      {result && <div className="bench-results">
        {result.comparisonSummary && <div className="bench-compare-banner">
          <strong>同屏对比结论：</strong><span>{result.comparisonSummary}</span>
        </div>}
        {result.cancelled && <div className="bench-channel-error">测试已被手动取消，以下为已完成的局部结果。</div>}
        <div className="bench-grid">
          {result.native && <BenchmarkChannelCard channel={result.native} />}
          {result.relay && <BenchmarkChannelCard channel={result.relay} />}
        </div>
      </div>}
    </section>
  </div>;
}

function VideoRuntimeModal({ runtime, onUpdate, onClose, onError }) {
  const [busy, setBusy] = useState(false);
  const [confirmUninstall, setConfirmUninstall] = useState(false);

  useEffect(() => {
    const app = backend();
    app?.GetVideoRuntimeStatus?.().then((st) => { if (st) onUpdate(st); }).catch(() => {});
  }, []);

  const badgeMap = {
    not_installed: { label: "未安装", cls: "missing" },
    installing: { label: "下载安装中", cls: "working" },
    ready: { label: "已就绪", cls: "ready" },
    error: { label: "安装失败", cls: "error" },
  };
  const badge = badgeMap[runtime.state] || badgeMap.not_installed;

  async function startInstall(force = false) {
    const app = backend();
    if (!app?.InstallVideoRuntime) return onError(new Error("客户端服务尚未就绪"));
    setBusy(true);
    setConfirmUninstall(false);
    try {
      const st = await app.InstallVideoRuntime(force);
      if (st) onUpdate(st);
    } catch (error) {
      onError(error);
    } finally {
      setBusy(false);
    }
  }

  async function cancelInstall() {
    const app = backend();
    if (!app?.CancelVideoRuntimeInstall) return;
    try {
      const st = await app.CancelVideoRuntimeInstall();
      if (st) onUpdate(st);
    } catch (error) {
      onError(error);
    }
  }

  async function refreshStatus() {
    const app = backend();
    if (!app?.RefreshVideoRuntimeStatus) return;
    setBusy(true);
    try {
      const st = await app.RefreshVideoRuntimeStatus();
      if (st) onUpdate(st);
    } catch (error) {
      onError(error);
    } finally {
      setBusy(false);
    }
  }

  async function openDir() {
    const app = backend();
    if (!app?.OpenVideoRuntimeDir) return;
    try {
      await app.OpenVideoRuntimeDir();
    } catch (error) {
      onError(error);
    }
  }

  async function uninstall() {
    const app = backend();
    if (!app?.UninstallVideoRuntime) return;
    setBusy(true);
    setConfirmUninstall(false);
    try {
      const st = await app.UninstallVideoRuntime();
      if (st) onUpdate(st);
    } catch (error) {
      onError(error);
    } finally {
      setBusy(false);
    }
  }

  const pkgs = runtime.packages || {};
  const tiles = [
    { label: "Python", value: runtime.pythonVersion || "—" },
    { label: "FFmpeg", value: runtime.ffmpegVersion || "—" },
    { label: "OpenCV", value: pkgs.opencv || "—" },
    { label: "NumPy", value: pkgs.numpy || "—" },
    { label: "SciPy", value: pkgs.scipy || "—" },
    { label: "Pillow", value: pkgs.pillow || "—" },
    { label: "磁盘占用", value: runtime.diskUsageMB ? runtime.diskUsageMB.toFixed(1) + " MB" : "—" },
    { label: "用户 PATH", value: runtime.pathSynced ? "已自动注册" : "待同步" },
  ];

  return <div className="modal-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget) onClose(); }}>
    <section className="vr-modal" role="dialog" aria-modal="true" aria-labelledby="vr-heading">
      <div className="modal-heading">
        <div className="vr-title-group">
          <h2 id="vr-heading">本地视频渲染组件</h2>
          <span className={"vr-badge " + badge.cls}>{badge.label}</span>
        </div>
        <button type="button" className="icon-button" aria-label="关闭组件管理" onClick={onClose}><X size={20} /></button>
      </div>

      <p className="vr-desc">
        采用按需下载方式，不打包进启动器本体。安装便携版 Python 3.11 + OpenCV + NumPy / SciPy + Pillow + FFmpeg 后，启动器会自动配置本机用户 PATH，通过云桥启动的 Codex 终端可直接调用 <code>python</code>、<code>ffmpeg</code>、<code>ffprobe</code> 完成视频剪辑与 MP4 渲染。
      </p>

      {runtime.installing && <div className="vr-progress-card">
        <div className="update-row"><strong>{runtime.message || "正在下载安装…"}</strong><span>{runtime.progress || 0}%</span></div>
        <div className="update-progress" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={runtime.progress || 0}>
          <span style={{ width: Math.max(3, runtime.progress || 0) + "%" }} />
        </div>
        <small className="vr-progress-hint">首次安装需下载 Python、视觉库与 FFmpeg（优先走国内镜像），请保持网络畅通。</small>
      </div>}

      {runtime.state === "error" && !runtime.installing && <div className="bench-channel-error">
        <strong>安装未完成：</strong>{runtime.error || runtime.message}
      </div>}

      {runtime.installed && !runtime.installing && <>
        <div className="vr-grid">
          {tiles.map((item) => <div key={item.label} className="vr-tile">
            <span>{item.label}</span>
            <strong title={item.value}>{item.value}</strong>
          </div>)}
        </div>
      </>}

      {runtime.installDir && <div className="vr-path-row">
        <span>安装目录</span>
        <code title={runtime.installDir}>{runtime.installDir}</code>
      </div>}

      <div className="vr-actions">
        {runtime.installing ? <>
          <button type="button" className="vr-btn danger" onClick={cancelInstall}>取消安装</button>
        </> : <>
          {!runtime.installed ? (
            <button type="button" className="vr-btn primary" disabled={busy} onClick={() => startInstall(false)}>
              <Download size={15} />一键下载安装
            </button>
          ) : (
            <button type="button" className="vr-btn secondary" disabled={busy} onClick={() => startInstall(true)}>
              <Download size={15} />重新安装
            </button>
          )}
          <button type="button" className="vr-btn secondary" disabled={busy} onClick={refreshStatus}>
            <RefreshCw size={15} />重新检测
          </button>
          <button type="button" className="vr-btn secondary" disabled={busy} onClick={openDir}>
            <FolderOpen size={15} />打开目录
          </button>
          {runtime.installed && (!confirmUninstall ? (
            <button type="button" className="vr-btn danger-ghost" disabled={busy} onClick={() => setConfirmUninstall(true)}>
              <Trash2 size={15} />卸载组件
            </button>
          ) : (
            <button type="button" className="vr-btn danger" disabled={busy} onClick={uninstall}>
              确认卸载并清理 PATH
            </button>
          ))}
        </>}
      </div>
    </section>
  </div>;
}

export function App() {
  const [connection, setConnection] = useState("api");
  const [apiModels, setApiModels] = useState([]);
  const [providerModels, setProviderModels] = useState([]);
  const [model, setModel] = useState(autoModel);
  const [showAllModels, setShowAllModels] = useState(false);
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);
  const [launched, setLaunched] = useState(false);
  const [launching, setLaunching] = useState(false);
  const launchLocked = useRef(false);
  const modelRevision = useRef(0);
  const [status, setStatus] = useState("正在读取本机配置…");
  const [notice, setNotice] = useState("");
  const [showKey, setShowKey] = useState(false);
  const [showSettings, setShowSettings] = useState(false);
  const [apiUrl, setApiUrl] = useState("https://api.velyn65.com/v1");
  const [apiKey, setApiKey] = useState("");
  const [hasKey, setHasKey] = useState(false);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [cloud, setCloud] = useState(emptyCloud);
  const [provider, setProvider] = useState("");
  const [runtimeState, setRuntimeState] = useState({ running: false, proxyRunning: false });
  const [version, setVersion] = useState("1.7.4");
  const [update, setUpdate] = useState(idleUpdate);
  const [updateInfo, setUpdateInfo] = useState(emptyUpdateInfo);
  const [bannerDismissed, setBannerDismissed] = useState(false);
  const forcedAutoStarted = useRef("");
  const [usage, setUsage] = useState(null);
  const [showUsage, setShowUsage] = useState(false);
  const [showBenchmark, setShowBenchmark] = useState(false);
  const [videoRuntime, setVideoRuntime] = useState(emptyVideoRuntime);
  const [showVideoRuntime, setShowVideoRuntime] = useState(false);
  const updating = activeUpdateStages.includes(update.stage);

  function showError(error) {
    const message = error?.message || String(error || "操作失败");
    setNotice(message);
    setStatus("操作失败：" + message);
  }

  function applyUpdateState(info) {
    if (!info) return;
    setUpdateInfo((prev) => {
      if (info.latest && info.latest !== prev.latest) setBannerDismissed(false);
      return { ...emptyUpdateInfo, ...info };
    });
    setUpdate((current) => {
      if (activeUpdateStages.includes(current.stage)) return current;
      if (info.available) {
        return {
          ...current,
          stage: "available",
          latest: info.latest || current.latest,
          notes: info.notes || "",
          message: (info.forced ? "发现必须更新的新版本 v" : "发现新版本 v") + info.latest,
        };
      }
      return current;
    });
  }

  useEffect(() => {
    const unsubscribeStatus = window.runtime?.EventsOn?.("bridge:status", setStatus);
    const unsubscribeUpdate = window.runtime?.EventsOn?.("bridge:update", (progress) => setUpdate((current) => ({ ...current, ...progress })));
    const unsubscribeUpdateState = window.runtime?.EventsOn?.("bridge:update-state", applyUpdateState);
    // Background startup sync pushes the refreshed relay model list here.
    const unsubscribeModels = window.runtime?.EventsOn?.("bridge:models", (state) => {
      if (!state) return;
      modelRevision.current = Math.max(modelRevision.current, state.modelRevision || 0);
      const found = state.models || [];
      setApiModels(found);
      setHasKey(Boolean(state.hasAPIKey));
      if (state.baseURL) setApiUrl(state.baseURL);
      setModel((prev) => (prev !== autoModel && found.includes(prev) ? prev : found.includes(autoModel) ? autoModel : state.selectedModel || found[0] || autoModel));
    });
    const unsubscribeVideo = window.runtime?.EventsOn?.("bridge:video-runtime", (st) => { if (st) setVideoRuntime(st); });
    const triggerResumeCheck = () => {
      if (document.visibilityState === "hidden") return;
      backend()?.TriggerResumeUpdateCheck?.().catch?.(() => {});
    };
    document.addEventListener("visibilitychange", triggerResumeCheck);
    window.addEventListener("focus", triggerResumeCheck);
    const unsubscribe = () => {
      unsubscribeStatus?.();
      unsubscribeUpdate?.();
      unsubscribeUpdateState?.();
      unsubscribeModels?.();
      unsubscribeVideo?.();
      document.removeEventListener("visibilitychange", triggerResumeCheck);
      window.removeEventListener("focus", triggerResumeCheck);
    };
    const app = backend();
    if (!app) {
      setStatus("客户端服务尚未就绪");
      return () => unsubscribe?.();
    }
    app.GetState().then((state) => {
      // Don't overwrite a newer list already delivered by the startup sync.
      const syncedAlready = (state.modelRevision || 0) < modelRevision.current;
      const found = syncedAlready ? null : state.models || [];
      setApiUrl(state.baseURL || "https://api.velyn65.com/v1");
      setHasKey(Boolean(state.hasAPIKey));
      setSaved(Boolean(state.hasAPIKey));
      if (found) {
        setApiModels(found);
        setModel(found.includes(autoModel) ? autoModel : state.selectedModel || autoModel);
      }
      setVersion(state.version || "1.7.4");
      if (state.update) applyUpdateState(state.update);
      app.GetVideoRuntimeStatus?.().then((st) => { if (st) setVideoRuntime(st); }).catch(() => {});
      setStatus(state.status || "准备就绪");
      setCloud(state.cloud || emptyCloud);
      setRuntimeState(state);
      setLaunched(Boolean(state.running));
      launchLocked.current = Boolean(state.running);
    }).catch(showError);
    return () => unsubscribe?.();
  }, []);

  useEffect(() => {
    if (!updateInfo.forced) {
      forcedAutoStarted.current = "";
      return;
    }
    const blockEscape = (event) => {
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
      }
    };
    window.addEventListener("keydown", blockEscape, true);
    const targetKey = updateInfo.latest || "__forced__";
    if (forcedAutoStarted.current !== targetKey) {
      forcedAutoStarted.current = targetKey;
      void installUpdate();
    }
    return () => window.removeEventListener("keydown", blockEscape, true);
  }, [updateInfo.forced, updateInfo.latest]);

  useEffect(() => {
    const app = backend();
    if (!app) return;
    let active = true;
    let pending = false;
    const timer = setInterval(async () => {
      if (pending || launching) return;
      pending = true;
      try {
        const state = await app.GetState();
        if (active) {
          setRuntimeState(state);
          setLaunched(Boolean(state.running));
          launchLocked.current = Boolean(state.running);
        }
      } catch (_) { /* Keep the last known state during a transient bridge error. */ }
      finally { pending = false; }
    }, 2000);
    return () => { active = false; clearInterval(timer); };
  }, [launching]);

  async function exportDiagnostics() {
    try { const result = await backend()?.ExportDiagnostics(); if (result) setStatus(result); }
    catch (error) { showError(error); }
  }

  async function refreshUsage() {
    try {
      setUsage(await backend()?.GetUsage?.() || null);
    } catch {
      setUsage(null);
    }
  }

  useEffect(() => {
    if (!hasKey) return undefined;
    void refreshUsage();
    const timer = setInterval(refreshUsage, usageRefreshMs);
    return () => clearInterval(timer);
  }, [hasKey, apiUrl]);

  function chooseConnection(next) {
    setConnection(next);
    setNotice("");
    setShowAllModels(false);
    const found = next === "api" ? apiModels : next === "bridge" ? providerModels : [];
    setModel(found.includes(autoModel) ? autoModel : found[0] || autoModel);
  }

  async function saveConnection() {
    const app = backend();
    if (!app) return showError(new Error("客户端服务尚未启动"));
    setBusy(true);
    setNotice("");
    try {
      const state = await app.SaveConnection(apiUrl, apiKey, autoModel);
      const found = state.models || [];
      setApiUrl(state.baseURL);
      setApiModels(found);
      setModel(found.includes(autoModel) ? autoModel : state.selectedModel || autoModel);
      setHasKey(Boolean(state.hasAPIKey));
      setApiKey("");
      setSaved(true);
      setStatus("Key 已加密保存，已同步 " + found.filter((item) => item !== autoModel).length + " 个模型。");
      void refreshUsage();
    } catch (error) {
      showError(error);
    } finally {
      setBusy(false);
    }
  }

  async function selectProvider(value) {
    setProvider(value);
    setProviderModels([]);
    setModel(autoModel);
    setShowAllModels(false);
    const app = backend();
    if (!app || !value) return;
    const found = await app.FetchProviderModels(value);
    setProviderModels(found || []);
    setModel((found || []).includes(autoModel) ? autoModel : found?.[0] || autoModel);
  }

  async function loginCloud() {
    const app = backend();
    if (!app) return showError(new Error("客户端服务尚未启动"));
    setBusy(true);
    setNotice("");
    try {
      const result = await app.LoginCloud(email, password);
      setCloud(result);
      setPassword("");
      await selectProvider(result.providers?.[0] || "");
      setStatus("云桥账号已登录，模型已同步。");
    } catch (error) {
      showError(error);
    } finally {
      setBusy(false);
    }
  }

  async function logoutCloud() {
    const app = backend();
    if (!app) return;
    try {
      setCloud(await app.LogoutCloud());
      setProvider("");
      setProviderModels([]);
      setModel(autoModel);
      setStatus("已退出云桥账号。");
    } catch (error) {
      showError(error);
    }
  }

  async function launch() {
    if (updateInfo.forced) {
      showError(new Error("当前版本已停止支持，请先完成强制更新后再启动 Codex。"));
      return;
    }
    if (launchLocked.current || busy) return;
    const app = backend();
    if (!app) return showError(new Error("客户端服务尚未启动"));
    setBusy(true);
    setNotice("");
    launchLocked.current = true;
    setLaunching(true);
    setStatus("正在启动 Codex…");
    if (connection === "api") void refreshUsage();
    try {
      const result = await app.Launch(connection, provider, model, apiUrl, apiKey);
      const state = await app.GetState();
      setRuntimeState(state);
      setLaunched(Boolean(state.running));
      launchLocked.current = Boolean(state.running);
      if (!state.running) throw new Error("未检测到官方 Codex 进程，请重试或导出诊断日志。");
      setStatus(result || "Codex 已启动。");
    } catch (error) {
      // A failed launch must unlock immediately; polling can subsequently detect
      // a process that survived a later localization/injection error.
      launchLocked.current = false;
      setLaunched(false);
      showError(error);
    } finally {
      setLaunching(false);
      setBusy(false);
    }
  }

  async function checkUpdates() {
    const app = backend();
    if (!app) return showError(new Error("客户端服务尚未启动"));
    setNotice("");
    setUpdate({ ...idleUpdate, stage: "checking", message: "正在检查更新…" });
    try {
      const result = await app.CheckUpdates();
      applyUpdateState(result);
      if (!result.available) {
        setUpdate({ ...idleUpdate, stage: "latest", message: "已是最新版 v" + result.current });
        return setStatus("云桥客户端 v" + result.current + " 已是最新版。");
      }
      setUpdate({ ...idleUpdate, stage: "available", latest: result.latest, notes: result.notes || "", message: (result.forced ? "发现必须更新的新版本 v" : "发现新版本 v") + result.latest });
    } catch (error) {
      setUpdate({ ...idleUpdate, stage: "error", message: "检查更新失败：" + (error?.message || error) });
      showError(error);
    }
  }

  function openDownloadURL(rawURL) {
    if (!rawURL) return;
    const app = backend();
    if (app?.OpenExternalURL) {
      app.OpenExternalURL(rawURL).catch(showError);
      return;
    }
    window.open(rawURL, "_blank", "noopener,noreferrer");
  }

  async function installUpdate() {
    const app = backend();
    if (!app) return showError(new Error("客户端服务尚未启动"));
    setBusy(true);
    setUpdate((current) => ({ ...current, stage: "downloading", percent: 0, message: "正在准备下载…" }));
    try {
      await app.InstallUpdate();
    } catch (error) {
      setUpdate((current) => ({ ...current, stage: "error", message: "更新失败：" + (error?.message || error) }));
      showError(error);
    } finally {
      setBusy(false);
    }
  }

  const updateBar = <div className="update-progress" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={update.percent}><span style={{ width: Math.max(3, update.percent) + "%" }} /></div>;

  const fetched = connection === "api" ? apiModels : connection === "bridge" ? providerModels : [];
  const modelOptions = fetched.length ? [autoModel, ...fetched.filter((item) => item !== autoModel)] : [];
  const visibleModels = showAllModels ? modelOptions : modelOptions.slice(0, 5);
  const ready = connection === "official" || (connection === "api" ? saved && Boolean(fetched.length) : cloud.loggedIn && Boolean(provider) && Boolean(fetched.length));
  const fetchedCount = fetched.filter((item) => item !== autoModel).length;

  return <div className="desktop-shell">
    <header className="topbar">
      <div className="brand-lockup"><div className="brand-mark"><Link2 size={24} strokeWidth={2.8} /></div><strong>云桥</strong><span>Codex Bridge</span><i /><small>熙楠</small></div>
      <div className="top-actions"><span className="connection-state"><span className={"status-dot " + (runtimeState.upstreamStatus || !ready ? "pending" : "")} />{runtimeState.upstreamStatus || (launched ? runtimeState.proxyRunning ? "Codex 与代理运行中" : "Codex 运行中" : runtimeState.proxyRunning ? "代理运行中" : ready ? "配置已就绪" : "等待配置")}</span><button type="button" className={"video-pill " + videoRuntime.state} title="本地视频渲染组件（Python + OpenCV + FFmpeg）" onClick={() => setShowVideoRuntime(true)}><Film size={15} /><span>{videoRuntime.installing ? `安装中 ${videoRuntime.progress}%` : videoRuntime.installed ? "视频组件" : "视频组件"}</span>{videoRuntime.installed && !videoRuntime.installing && <i className="video-pill-dot" />}</button><button type="button" className="icon-button" aria-label="设置" title="设置" onClick={() => setShowSettings(true)}><Settings2 size={21} /></button><div className="window-controls"><button type="button" className="window-button" aria-label="最小化" onClick={() => window.runtime?.WindowMinimise?.()}><Minus size={19} /></button><button type="button" className="window-button" aria-label="最大化或还原" onClick={() => window.runtime?.WindowToggleMaximise?.()}><Square size={15} /></button><button type="button" className="window-button close" aria-label="关闭" onClick={() => backend()?.Close?.().catch(showError)}><X size={18} /></button></div></div>
    </header>

    <main className="workspace">
      <h1>准备启动 Codex</h1>
      <section className="work-section" aria-labelledby="connection-heading">
        <h2 id="connection-heading">连接类型</h2>
        <div className="connection-options" role="group" aria-label="连接类型">
          {Object.entries(connections).filter(([key]) => !hiddenConnections.includes(key) || key === connection).map(([key, label]) => <button key={key} type="button" className={"connection-option " + (connection === key ? "selected" : "")} aria-pressed={connection === key} onClick={() => chooseConnection(key)}>{key === "api" ? <Link2 size={20} /> : key === "bridge" ? <UserRound size={20} /> : <ShieldCheck size={20} />}{label}</button>)}
        </div>
      </section>

      <section className="connection-config" aria-label="连接配置">
        {connection === "api" && <div className="api-fields">
          <div className="field-row"><label htmlFor="api-url">接口地址</label><input id="api-url" type="url" autoComplete="off" value={apiUrl} onChange={(event) => { setApiUrl(event.target.value); setSaved(false); }} placeholder="https://api.velyn65.com/v1" /></div>
          <div className="field-row"><label htmlFor="api-key">API Key</label><div className="key-input"><input id="api-key" type={showKey ? "text" : "password"} autoComplete="off" spellCheck="false" value={apiKey} onChange={(event) => { setApiKey(event.target.value); setSaved(false); }} placeholder={hasKey ? "已加密保存，留空继续使用" : "输入 API Key"} /><button type="button" className="eye-button" aria-label={showKey ? "隐藏 Key" : "显示 Key"} onClick={() => setShowKey(!showKey)}>{showKey ? <EyeOff size={17} /> : <Eye size={17} />}</button></div></div>
          <button type="button" className="save-button" onClick={saveConnection} disabled={busy}>{busy ? "正在同步…" : "保存并同步模型"}</button>
        </div>}
        {connection === "api" && usage && <div className={"usage-strip" + (usage.hasBalance && usage.balance < lowBalance ? " low" : "")}>
          <div><span>账户余额</span><strong>{usage.hasBalance ? money(usage.balance, usage.unit) : "—"}</strong><small>{usage.hasBalance && usage.balance < lowBalance ? "余额不足 $" + lowBalance + "，请及时充值" : usage.plan || "当前 API Key"}</small></div>
          <div><span>今日消耗</span><strong>{money(usage.todayCost, usage.unit)}</strong><small>{usage.todayRequests} 次请求</small></div>
          <div><span>累计消耗</span><strong>{money(usage.totalCost, usage.unit)}</strong><small>{usage.totalRequests} 次 · {tokenCount(usage.totalTokens)} tokens</small></div>
          <button type="button" className="text-button" onClick={() => setShowUsage(true)}>明细</button>
        </div>}
        {connection === "bridge" && (!cloud.loggedIn ? <div className="cloud-fields"><div className="field-row"><label htmlFor="cloud-email">云桥账号</label><input id="cloud-email" type="email" autoComplete="username" value={email} onChange={(event) => setEmail(event.target.value)} placeholder="邮箱" /></div><div className="field-row"><label htmlFor="cloud-password">密码</label><input id="cloud-password" type="password" autoComplete="current-password" value={password} onChange={(event) => setPassword(event.target.value)} placeholder="密码" /></div><button className="save-button" onClick={loginCloud} disabled={busy}>{busy ? "正在登录…" : "登录并同步模型"}</button></div> : <div className="cloud-connected"><div><strong>{cloud.identity || "云桥账号已连接"}</strong><span>{cloud.groups || "已读取订阅"}</span></div><div className="provider-options" role="group" aria-label="选择上游">{(cloud.providers || []).map((item) => <button key={item} className={"provider " + (provider === item ? "selected" : "")} aria-pressed={provider === item} onClick={() => selectProvider(item)}>{item}</button>)}</div><button className="text-button" onClick={logoutCloud}>退出登录</button></div>)}
        {connection === "official" && <div className="official-info"><ShieldCheck size={21} /><span>使用官方账号启动；请在 Codex 中登录 ChatGPT。</span></div>}
      </section>

      {connection !== "official" && <section className="model-section" aria-labelledby="model-heading">
        <div className="model-heading"><h2 id="model-heading">可用模型</h2><span>{fetchedCount ? "已同步 " + fetchedCount + " 个" : "保存或登录后自动同步"}</span></div>
        {modelOptions.length ? <div className="model-options" role="group" aria-label="选择启动模型">
          {visibleModels.map((item) => <button key={item} type="button" className={"model-option " + (model === item ? "selected" : "")} aria-pressed={model === item} onClick={() => setModel(item)}>{model === item && <Check size={17} strokeWidth={2.7} />}{item === autoModel ? "智能模型" : item}</button>)}
          {modelOptions.length > 5 && <button type="button" className="text-button more-button" aria-expanded={showAllModels} onClick={() => setShowAllModels(!showAllModels)}>{showAllModels ? "收起" : "查看更多"}</button>}
        </div> : <div className="empty-models"><span className="model-option selected"><Check size={17} />智能模型</span><span>模型同步后即可选择</span></div>}
        <p className="model-hint"><span className="status-dot" />智能模型会根据任务自动路由；也可以手动选择已同步的模型</p>
      </section>}

      <button type="button" className="launch-button" onClick={launch} disabled={busy || launched || !ready || updateInfo.forced}><Play size={22} fill="currentColor" strokeWidth={1.5} />{updateInfo.forced ? "请先更新客户端" : launched ? "Codex 已启动" : launching ? "正在启动…" : busy ? "正在处理…" : "启动 Codex"}</button>
      <p className="launch-footnote">{updateInfo.forced ? "当前版本已停止支持，请完成强制更新后再启动 Codex。" : launched ? "Codex 已启动，请保持云桥客户端运行。修改连接或模型将在下次启动生效。" : ready ? "已准备就绪，将使用所选配置启动 Codex CLI。" : "请先完成连接配置"}</p>
    </main>

    <footer className="status-line" role="status" aria-live="polite"><span>{status}</span><span>云桥客户端 v{version}</span></footer>
    {showSettings && <div className="modal-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget) setShowSettings(false); }}>
      <section className="settings-modal" role="dialog" aria-modal="true" aria-labelledby="settings-heading">
        <div className="modal-heading"><h2 id="settings-heading">客户端设置</h2><button className="icon-button" aria-label="关闭设置" onClick={() => setShowSettings(false)}><X size={20} /></button></div>
        <div className="setting-item"><div><strong>客户端版本</strong><span>当前版本 v{version}</span></div><button className="text-button" onClick={checkUpdates} disabled={busy || updating}>{update.stage === "checking" ? "正在检查…" : "检查更新"}</button></div>
        {update.stage !== "idle" && <div className={"update-panel " + update.stage}>
          <div className="update-row"><strong>{update.message}</strong>{updating && update.stage !== "checking" && <span>{update.percent}%</span>}</div>
          {updating && update.stage !== "checking" && updateBar}
          {update.stage === "available" && <>{update.notes && <p className="update-notes">{update.notes}</p>}<button className="update-button" onClick={installUpdate} disabled={busy}>立即更新到 v{update.latest}</button></>}
          {update.stage === "restarting" && <p className="update-notes">客户端将自动关闭并重新打开，请稍候。</p>}
          {update.stage === "error" && <button className="text-button" onClick={checkUpdates}>重试</button>}
        </div>}
        <div className="setting-item"><div><strong>诊断日志</strong><span>导出启动和更新记录，自动隐藏凭据</span></div><button className="text-button" onClick={exportDiagnostics}>导出诊断</button></div>
        <div className="setting-item"><div><strong>降智 / 智力测试</strong><span>原生登录与中转双通道同屏实测，核对模型与思考深度</span></div><button className="text-button" onClick={() => { setShowSettings(false); setShowBenchmark(true); }}>打开测试</button></div>
        <div className="setting-item"><div><strong>本地视频渲染组件</strong><span>{videoRuntime.installing ? `正在下载安装（${videoRuntime.progress}%）` : videoRuntime.installed ? `已就绪 · Python ${videoRuntime.pythonVersion || "3.11"} · FFmpeg ${videoRuntime.ffmpegVersion || ""}` : "按需下载便携版 Python + OpenCV + NumPy/SciPy + Pillow + FFmpeg"}</span></div><button className="text-button" onClick={() => { setShowSettings(false); setShowVideoRuntime(true); }}>打开管理</button></div>
        <div className="setting-item"><div><strong>本机连接</strong><span>代理仅在本机运行，退出客户端后停止</span></div></div>
        <div className="setting-item"><div><strong>API Key 保护</strong><span>使用 Windows DPAPI 加密保存在本机</span></div></div>
      </section>
    </div>}
    {updating && !showSettings && !updateInfo.forced && <button type="button" className="update-banner" onClick={() => setShowSettings(true)}>
      <div className="update-row"><strong>{update.message}</strong><span>{update.stage === "checking" ? "" : update.percent + "%"}</span></div>
      {update.stage !== "checking" && updateBar}
    </button>}
    {updateInfo.available && !updateInfo.forced && !updating && !showSettings && !bannerDismissed && <div className="update-available-banner" role="status">
      <div className="update-available-text">
        <strong>发现新版本 v{updateInfo.latest}</strong>
        {updateInfo.notes && <span>{updateInfo.notes}</span>}
      </div>
      <div className="update-available-actions">
        <button type="button" className="update-button" onClick={installUpdate} disabled={busy}>立即更新</button>
        <button type="button" className="icon-button" aria-label="稍后提醒" onClick={() => setBannerDismissed(true)}><X size={16} /></button>
      </div>
    </div>}
    {updateInfo.forced && <div className="modal-backdrop forced-update-backdrop">
      <section className="forced-update-modal" role="alertdialog" aria-modal="true" aria-labelledby="forced-update-heading">
        <div className="forced-update-head">
          <span className="forced-update-badge">必须更新</span>
          <h2 id="forced-update-heading">发现必须更新的新版本 v{updateInfo.latest}</h2>
        </div>
        <p className="forced-update-lead">发现必须更新的新版本 v{updateInfo.latest}，当前版本 v{updateInfo.current || version} 已停止支持，请更新后继续使用</p>
        {updateInfo.forceMessage && <div className="forced-update-message">{updateInfo.forceMessage}</div>}
        {updateInfo.notes && <div className="forced-update-notes-box">
          <span>更新内容</span>
          <p className="update-notes">{updateInfo.notes}</p>
        </div>}
        {update.stage !== "error" ? <div className="forced-update-progress-box">
          <div className="update-row">
            <strong>{update.message || ("正在下载 v" + updateInfo.latest + "…")}</strong>
            <span>{update.stage === "checking" ? "" : (update.percent || 0) + "%"}</span>
          </div>
          {updateBar}
          {update.stage === "restarting" && <p className="forced-update-hint">更新已通过 SHA-256 校验，客户端将自动关闭并重启，请稍候。</p>}
        </div> : <div className="forced-update-error-box">
          <strong>{update.message || "更新失败，请重试或手动下载。"}</strong>
          <div className="forced-update-actions">
            <button type="button" className="update-button" onClick={installUpdate} disabled={busy}>重试</button>
            {updateInfo.downloadURL && <a className="forced-manual-link" href={updateInfo.downloadURL} target="_blank" rel="noopener noreferrer" onClick={(event) => { event.preventDefault(); openDownloadURL(updateInfo.downloadURL); }}>手动下载</a>}
          </div>
        </div>}
      </section>
    </div>}
    {showUsage && usage && <UsageDetail usage={usage} onClose={() => setShowUsage(false)} />}
    {showBenchmark && <BenchmarkModal initialModel={model} onClose={() => setShowBenchmark(false)} />}
    {videoRuntime.installing && !showVideoRuntime && !updating && <button type="button" className="update-banner" onClick={() => setShowVideoRuntime(true)}>
      <div className="update-row"><strong>{videoRuntime.message || "正在安装本地视频渲染组件…"}</strong><span>{videoRuntime.progress}%</span></div>
      <div className="update-progress" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={videoRuntime.progress}><span style={{ width: Math.max(3, videoRuntime.progress) + "%" }} /></div>
    </button>}
    {showVideoRuntime && <VideoRuntimeModal runtime={videoRuntime} onUpdate={setVideoRuntime} onClose={() => setShowVideoRuntime(false)} onError={showError} />}
    {notice && <div className="toast" role="alert">{notice}<button type="button" aria-label="关闭提示" onClick={() => setNotice("")}><X size={15} /></button></div>}
  </div>;
}

