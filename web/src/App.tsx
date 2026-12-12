import {
  createContext,
  useContext,
  useEffect,
  useState,
  type FormEvent,
} from "react";
import {
  Link,
  Navigate,
  NavLink,
  Outlet,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router-dom";
import {
  Archive,
  ArrowRight,
  ArrowUpRight,
  Box,
  ChevronDown,
  ChevronRight,
  FolderOpen,
  GitBranch as Github,
  KeyRound,
  Layers,
  Leaf,
  LogOut,
  Menu,
  Plus,
  Settings,
  ShieldCheck,
  X,
} from "lucide-react";
import { api, clearCredentials, setCsrfToken } from "./api";
import { PixelLogo } from "./Logo";
import { ThemeSwitch } from "./theme";
import type { SessionStatus } from "./types";
import { passwordError } from "./security";
import {
  comma,
  date,
  Empty,
  ErrorBox,
  Heading,
  Loading,
  Notice,
  Submit,
  text,
  typeNames,
  useLoad,
  Field,
} from "./ui";
import { ProjectDetail, Projects } from "./pages/Projects";
import { Publish } from "./pages/Publish";
import { Tokens } from "./pages/Tokens";
import { SettingsPage } from "./pages/Settings";

const Session = createContext<{ status: SessionStatus; refresh: () => void }>({
  status: { initialized: false, authenticated: false },
  refresh: () => undefined,
});
export function useSession() {
  return useContext(Session);
}
function Brand({ light = false }: { light?: boolean }) {
  return (
    <Link className={`brand ${light ? "light" : ""}`} to="/">
      <span className="brand-mark">
        <PixelLogo size={24} />
      </span>
      <span>
        Ni<span className="brand-dash">—</span>SourceBucket
        <small>私人工坊档案室</small>
      </span>
    </Link>
  );
}
export function App() {
  const state = useLoad(() => api.status());
  useEffect(() => {
    setCsrfToken(state.data?.csrf_token);
  }, [state.data]);
  if (state.loading)
    return (
      <div className="boot">
        <Brand />
        <Loading label="正在打开你的档案室…" />
      </div>
    );
  if (!state.data)
    return (
      <div className="boot">
        <Brand />
        <div className="boot-error">
          <ErrorBox error={state.error} retry={state.reload} />
          <p>无法连接到后端服务，请检查服务是否正常运行。</p>
        </div>
      </div>
    );
  return (
    <Session value={{ status: state.data, refresh: state.reload }}>
      <Routes>
        <Route path="/" element={<Landing />} />
        <Route path="/setup" element={<AuthPage setup />} />
        <Route path="/login" element={<AuthPage />} />
        <Route path="/app" element={<Protected />}>
          <Route index element={<DashboardPage />} />
          <Route path="projects" element={<Projects />} />
          <Route path="projects/:id" element={<ProjectDetail />} />
          <Route path="projects/:id/publish" element={<Publish />} />
          <Route path="tokens" element={<Tokens />} />
          <Route path="settings/*" element={<SettingsPage />} />
          <Route path="*" element={<NotFound />} />
        </Route>
        <Route path="*" element={<NotFound />} />
      </Routes>
    </Session>
  );
}
function Landing() {
  const { status } = useSession();
  const target = !status.initialized
    ? "/setup"
    : status.authenticated
    ? "/app"
    : "/login";
  return (
    <div className="landing">
      <header className="public-header">
        <Brand />
        <div className="public-links">
          <span className="private-badge">
            <span />
            PRIVATE WORKSHOP
          </span>
          <ThemeSwitch compact />
          <Link className="text-link" to={target}>
            {status.authenticated
              ? "打开工作台"
              : status.initialized
              ? "登录档案室"
              : "开始初始化"}
            <ArrowUpRight size={17} />
          </Link>
        </div>
      </header>
      <main>
        <section className="landing-hero">
          <div className="hero-copy">
            <span className="eyebrow">
              <span className="small-rule" />
              为自己的世界，认真归档
            </span>
            <h1>
              每一次创造，
              <br />
              都有它的<span>来处。</span>
            </h1>
            <p>
              模组、整合包、资源与光影。
              <br />
              在一处安静、有序的私人工坊里，
              <br />
              收存、发布，也分享给恰好需要的人。
            </p>
            <div className="hero-actions">
              <Link className="button primary" to={target}>
                {!status.initialized ? "建立我的档案室" : "进入我的档案室"}
                <ArrowRight size={18} />
              </Link>
              <span className="micro">
                PRIVATE BY DESIGN
                <br />
                你的文件，你的边界。
              </span>
            </div>
          </div>
          <div className="archive-art" aria-hidden="true">
            <div className="art-coordinate">NSB / PERSONAL ARCHIVE</div>
            <div className="archive-folder back">
              <span>04 / 光影</span>
            </div>
            <div className="archive-folder middle">
              <span>03 / 资源包</span>
            </div>
            <div className="archive-folder front">
              <div className="folder-tab" />
              <span className="folder-index">01—04</span>
              <PixelLogo size={64} />
              <div className="folder-title">
                留存世界的
                <br />
                另一种方式。
              </div>
              <span className="folder-caption">
                NI—SOURCEBUCKET
                <br />
                CRAFTED. COLLECTED. KEPT.
              </span>
            </div>
            <div className="art-bottom">
              <span>
                <span className="status-dot" /> 自托管 · 私有优先
              </span>
              <span>不止是文件。</span>
            </div>
          </div>
        </section>
        <section className="feature-strip">
          <div>
            <Archive size={20} />
            <span>
              <strong>有序的版本档案</strong>
              <small>按项目收存，保留每次迭代</small>
            </span>
          </div>
          <div>
            <Layers size={20} />
            <span>
              <strong>自动理解你的文件</strong>
              <small>从真实元数据开始发布</small>
            </span>
          </div>
          <div>
            <ShieldCheck size={20} />
            <span>
              <strong>恰到好处的访问权</strong>
              <small>细粒 Token 与限时分享</small>
            </span>
          </div>
        </section>
        <section className="landing-note">
          <span className="eyebrow">LESS NOISE. MORE CRAFT.</span>
          <p>
            不必为私藏的作品，
            <br />
            建造一整个互联网。
          </p>
          <span>一个属于自己的 Minecraft 资源档案室。</span>
        </section>
      </main>
      <footer className="public-footer">
        <Brand />
        <span>为创造留白，为文件归档。</span>
        <span className="mono">SELF-HOSTED / NI-SOURCEBUCKET</span>
      </footer>
    </div>
  );
}
function AuthPage({ setup = false }: { setup?: boolean }) {
  const { status, refresh } = useSession();
  const navigate = useNavigate();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [showRecovery, setShowRecovery] = useState(false);
  if (status.authenticated) return <Navigate to="/app" replace />;
  if (setup && status.initialized) return <Navigate to="/login" replace />;
  if (!setup && !status.initialized) return <Navigate to="/setup" replace />;
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    const password = String(form.get("password") ?? "");
    const validation = passwordError(password);
    if (validation) {
      setError(new Error(validation));
      return;
    }
    setError(null);
    setBusy(true);
    try {
      if (setup)
        await api.setup({
          username: text(form, "username"),
          password,
          setup_token: text(form, "setup_token"),
        });
      else await api.login({ username: text(form, "username"), password });
      refresh();
      navigate("/app", { replace: true });
    } catch (error) {
      setError(error);
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="auth-layout">
      <aside className="auth-aside">
        <Brand light />
        <div>
          <span className="eyebrow">
            {setup ? "A NEW WORKSHOP" : "WELCOME BACK"}
          </span>
          <h1>
            {setup ? (
              <>
                让你的世界，
                <br />
                有一处安放。
              </>
            ) : (
              <>
                好久不见。
                <br />
                档案都在这里。
              </>
            )}
          </h1>
          <p>
            私有托管，清晰归档。
            <br />
            把注意力留给下一次创造。
          </p>
        </div>
        <span className="mono">NI—SOURCEBUCKET / PRIVATE ARCHIVE</span>
      </aside>
      <main className="auth-main">
        <div className="auth-topbar">
          <Link to="/" className="back-link">
            ← 返回首页
          </Link>
          <ThemeSwitch compact />
        </div>
        <div className="auth-form">
          <span className="eyebrow">
            {setup ? "01 / INITIALIZE" : "ENTER THE ARCHIVE"}
          </span>
          <h2>{setup ? "建立你的档案室" : "登录档案室"}</h2>
          <p>
            {setup
              ? "创建唯一管理员。初始化令牌请从服务端启动日志或配置中获取。"
              : "使用管理员账号登录。"}
          </p>
          {setup && (
            <Notice>初始化只开放一次。请妥善保管管理员密码与部署密钥。</Notice>
          )}
          <form onSubmit={submit} className="form-stack">
            {setup && (
              <Field label="初始化令牌" hint="不要将初始化令牌分享给其他人。">
                <input
                  name="setup_token"
                  type="password"
                  autoComplete="off"
                  required
                />
              </Field>
            )}
            <Field label="用户名">
              <input
                name="username"
                autoComplete="username"
                required
                maxLength={64}
              />
            </Field>
            <Field label="密码">
              <input
                name="password"
                type="password"
                autoComplete={setup ? "new-password" : "current-password"}
                required
              />
            </Field>
            {Boolean(error) && <ErrorBox error={error} />}
            <Submit busy={busy}>
              {setup ? "完成初始化" : "安全登录"}
              <ArrowRight size={17} />
            </Submit>
          </form>
          {!setup && (
            <div className={`auth-recovery ${showRecovery ? "is-open" : ""}`}>
              <button
                type="button"
                className="auth-recovery-trigger"
                aria-expanded={showRecovery}
                onClick={() => setShowRecovery((prev) => !prev)}
              >
                <span>忘记管理员密码？通过 .env 覆盖重置</span>
                <ChevronDown size={15} />
              </button>
              {showRecovery && (
                <div className="auth-recovery-panel">
                  <p>
                    如果忘记当前管理员账号或密码，可在服务端 <code>.env</code>{" "}
                    配置文件中预设管理员凭据，重启服务后将自动覆盖当前管理员账号与密码（并立即失效旧会话）：
                  </p>
                  <pre className="recovery-code">{`NSB_INIT_ADMIN_USER=新的管理员用户名\nNSB_INIT_ADMIN_PASS=新的强密码（至少 12 位）`}</pre>
                  <ol className="auth-recovery-steps">
                    <li>
                      在服务端 <code>.env</code>（或进程环境变量）中同时填写{" "}
                      <code>NSB_INIT_ADMIN_USER</code> 与{" "}
                      <code>NSB_INIT_ADMIN_PASS</code>。
                    </li>
                    <li>
                      重启 Ni-SourceBucket 服务，新凭据将覆盖原管理员账户。
                    </li>
                    <li>
                      使用新账号密码登录成功后，请及时删除 <code>.env</code>{" "}
                      中的明文凭据以保障安全。
                    </li>
                  </ol>
                </div>
              )}
            </div>
          )}
        </div>
      </main>
    </div>
  );
}
function Protected() {
  const { status } = useSession();
  if (!status.initialized) return <Navigate to="/setup" replace />;
  if (!status.authenticated) return <Navigate to="/login" replace />;
  return <Shell />;
}
const navigation = [
  { to: "/app", label: "工作台", icon: Archive, end: true },
  { to: "/app/projects", label: "项目档案", icon: FolderOpen },
  { to: "/app/tokens", label: "API Token", icon: KeyRound },
  { to: "/app/settings", label: "工坊设置", icon: Settings },
];
function Shell() {
  const { status, refresh } = useSession();
  const location = useLocation();
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  useEffect(() => {
    setOpen(false);
    window.scrollTo(0, 0);
  }, [location.pathname]);
  return (
    <div className="app-shell">
      <a className="skip-link" href="#main-content">
        跳到主要内容
      </a>
      {open && (
        <button
          className="sidebar-shade"
          aria-label="关闭导航"
          onClick={() => setOpen(false)}
        />
      )}
      <aside className={`sidebar ${open ? "is-open" : ""}`}>
        <Brand />
        <button
          className="mobile-close icon-button"
          onClick={() => setOpen(false)}
          aria-label="关闭导航"
        >
          <X size={20} />
        </button>
        <div className="workspace-stamp">
          <span className="status-dot" />
          <span>
            我的私人工坊<small>PRIVATE WORKSPACE</small>
          </span>
          <Leaf size={15} />
        </div>
        <span className="nav-label">档案管理</span>
        <nav aria-label="主要导航">
          {navigation.map(({ to, label, icon: Icon, end }) => (
            <NavLink
              key={to}
              to={to}
              end={end}
              className={({ isActive }) =>
                `nav-item ${isActive ? "active" : ""}`
              }
            >
              <Icon size={18} strokeWidth={1.6} />
              <span>{label}</span>
              <ChevronRight size={13} className="nav-chevron" />
            </NavLink>
          ))}
        </nav>
        <div className="sidebar-note">
          <PixelLogo size={24} />
          <p>
            每一次迭代，
            <br />
            都值得好好收存。
          </p>
          <Link to="/app/projects">
            去看看项目 <ArrowUpRight size={13} />
          </Link>
        </div>
        <div className="sidebar-bottom">
          <div className="avatar">
            {status.user?.avatar || status.user?.avatar_url ? (
              <img
                className="sidebar-avatar-img"
                src={status.user.avatar || status.user.avatar_url}
                alt=""
              />
            ) : (
              (status.user?.display_name || status.user?.username || "管")
                .slice(0, 1)
                .toUpperCase()
            )}
          </div>
          <div>
            <strong>
              {status.user?.display_name || status.user?.username || "管理员"}
            </strong>
            <small>工坊管理员</small>
          </div>
          <button
            disabled={busy}
            className="icon-button"
            aria-label="退出登录"
            onClick={async () => {
              setBusy(true);
              try {
                await api.logout();
                clearCredentials();
                refresh();
              } catch (error) {
                setError(error);
                setBusy(false);
              }
            }}
          >
            <LogOut size={17} />
          </button>
        </div>
      </aside>
      <div className="app-body">
        <header className="topbar">
          <button
            className="mobile-menu icon-button"
            onClick={() => setOpen(true)}
            aria-label="打开导航"
            aria-expanded={open}
          >
            <Menu size={21} />
          </button>
          <div className="breadcrumbs">
            <span>我的工坊</span>
            <ChevronRight size={13} />
            <strong>
              {location.pathname.includes("settings")
                ? "工坊设置"
                : location.pathname.includes("tokens")
                ? "API Token"
                : location.pathname.includes("projects")
                ? "项目档案"
                : "工作台"}
            </strong>
          </div>
          <div className="topbar-right">
            <ThemeSwitch />
            <span className="topbar-private">
              <ShieldCheck size={14} />
              私有档案室
            </span>
          </div>
        </header>
        <main id="main-content" className="main-content">
          {Boolean(error) && <ErrorBox error={error} />}
          <Outlet />
        </main>
        <footer className="app-footer">
          <span>NI—SOURCEBUCKET</span>
          <span>为创造留白，为文件归档。</span>
        </footer>
      </div>
    </div>
  );
}
function DashboardPage() {
  const state = useLoad(() => api.projects());
  return (
    <>
      <Heading
        eyebrow="WORKSHOP / OVERVIEW"
        title="你好，欢迎回到工坊。"
        description="把零散的创造，收进有序的档案。"
        action={
          <Link className="button primary" to="/app/projects?new=1">
            <Plus size={17} />
            新建项目
          </Link>
        }
      />
      <section className="workshop-banner">
        <div>
          <span className="eyebrow">YOUR WORLD, WELL KEPT.</span>
          <h2>
            不止收存文件。
            <br />
            <span>也收存下一个世界的可能。</span>
          </h2>
          <Link to="/app/projects" className="text-link">
            整理我的项目
            <ArrowRight size={17} />
          </Link>
        </div>
        <div className="banner-emblem" aria-hidden="true">
          <PixelLogo size={96} />
          <span>
            PRIVATE
            <br />
            ARCHIVE
          </span>
        </div>
      </section>
      {state.loading ? (
        <Loading />
      ) : state.error ? (
        <ErrorBox error={state.error} retry={state.reload} />
      ) : (
        state.data && (
          <>
            <section className="stats-grid">
              {[
                {
                  label: "项目档案",
                  value: state.data.length,
                  note: "已收录项目",
                  icon: FolderOpen,
                },
                {
                  label: "发布版本",
                  value: state.data.reduce(
                    (sum, p) => sum + p.version_count,
                    0
                  ),
                  note: "已发布版本总数",
                  icon: Layers,
                },
                {
                  label: "累计下载",
                  value: state.data.reduce((sum, p) => sum + p.downloads, 0),
                  note: "总下载次数",
                  icon: ArrowUpRight,
                },
              ].map(({ label, value, note, icon: Icon }, index) => (
                <article key={label} className="stat">
                  <div>
                    <span>{label}</span>
                    <Icon size={18} />
                  </div>
                  <strong>
                    {comma(value)}
                    <small>/{String(index + 1).padStart(2, "0")}</small>
                  </strong>
                  <p>{note}</p>
                </article>
              ))}
            </section>
            <section className="panel">
              <div className="panel-heading">
                <div>
                  <span className="eyebrow">RECENTLY UPDATED</span>
                  <h2>最近整理的档案</h2>
                </div>
                <Link to="/app/projects" className="text-link">
                  全部项目
                  <ArrowUpRight size={16} />
                </Link>
              </div>
              {state.data.length === 0 ? (
                <Empty
                  title="你的档案室，等待第一件作品。"
                  action={
                    <Link className="button secondary" to="/app/projects?new=1">
                      <Plus size={16} />
                      创建第一个项目
                    </Link>
                  }
                >
                  从一份模组或整合包开始，让每个版本有迹可循。
                </Empty>
              ) : (
                <div className="project-rows">
                  {[...state.data]
                    .sort((a, b) => b.updated_at - a.updated_at)
                    .slice(0, 5)
                    .map((p) => (
                      <Link
                        className="project-row"
                        key={p.id}
                        to={`/app/projects/${encodeURIComponent(p.id)}`}
                      >
                        <span className={`project-glyph ${p.type}`}>
                          {p.icon ? (
                            <img
                              className="project-row-icon"
                              src={p.icon}
                              alt=""
                            />
                          ) : (
                            <Box size={23} />
                          )}
                        </span>
                        <div>
                          <strong>{p.name}</strong>
                          <small>{p.summary || "尚未填写简介"}</small>
                        </div>
                        <span className="tag">
                          {typeNames[p.type] || p.type}
                        </span>
                        <span className="muted row-date">
                          {date(p.updated_at)}
                        </span>
                        <ArrowUpRight size={17} />
                      </Link>
                    ))}
                </div>
              )}
            </section>
          </>
        )
      )}
      <section className="quick-links">
        <Link to="/app/tokens">
          <KeyRound size={20} />
          <div>
            <strong>让工具接入工坊</strong>
            <span>使用最小权限 API Token</span>
          </div>
          <ArrowUpRight size={17} />
        </Link>
        <Link to="/app/settings/github">
          <Github size={20} />
          <div>
            <strong>连接 GitHub 存储</strong>
            <span>配置 PAT 或 GitHub App</span>
          </div>
          <ArrowUpRight size={17} />
        </Link>
        <Link to="/app/settings">
          <Settings size={20} />
          <div>
            <strong>调整工坊配置</strong>
            <span>管理公共地址与默认存储</span>
          </div>
          <ArrowUpRight size={17} />
        </Link>
      </section>
    </>
  );
}
function NotFound() {
  return (
    <div className="not-found">
      <span className="eyebrow">404 / NOT IN THE ARCHIVE</span>
      <h1>这份档案不在这里。</h1>
      <p>页面可能已被移动，或地址有误。</p>
      <Link className="button primary" to="/">
        回到首页
        <ArrowRight size={17} />
      </Link>
    </div>
  );
}
