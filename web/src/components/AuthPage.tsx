import {
  useEffect,
  useId,
  useRef,
  useState,
  type FormEvent,
  type ReactNode,
} from "react";
import { ArrowLeft, ArrowRight } from "lucide-react";
import { Link, Navigate, useNavigate } from "react-router-dom";
import { api } from "../api";
import { passwordError } from "../security";
import { ThemeSwitch } from "../theme";
import type { SessionStatus } from "../types";
import { ErrorBox, Field, Notice, Submit, text } from "../ui";
import { CredentialRecovery } from "./CredentialRecovery";

type AuthView = "login" | "recovery";
type AuthScene = { view: AuthView; next?: AuthView };

export function AuthPage({
  setup = false,
  status,
  refresh,
  brand,
}: {
  setup?: boolean;
  status: SessionStatus;
  refresh: () => void;
  brand: ReactNode;
}) {
  const navigate = useNavigate();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [username, setUsername] = useState("");
  const [scene, setScene] = useState<AuthScene>({ view: "login" });
  const shell = useRef<HTMLDivElement>(null);
  const usernameInput = useRef<HTMLInputElement>(null);
  const passwordInput = useRef<HTMLInputElement>(null);
  const forgotButton = useRef<HTMLButtonElement>(null);
  const backButton = useRef<HTMLButtonElement>(null);
  const shouldFocus = useRef(false);
  const submitting = useRef(false);
  const mounted = useRef(true);
  const titleId = useId();
  const errorId = useId();
  const leaving = scene.next !== undefined;
  const recovering = !setup && scene.view === "recovery";

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  useEffect(() => {
    if (!scene.next) return;
    const motion = window.matchMedia("(prefers-reduced-motion: reduce)");
    function finish() {
      setScene((current) => (current.next ? { view: current.next } : current));
    }
    if (motion.matches) {
      finish();
      return;
    }
    // Also finish when animation events are interrupted or motion is disabled.
    const timer = window.setTimeout(finish, 240);
    function motionChanged() {
      if (motion.matches) finish();
    }
    motion.addEventListener("change", motionChanged);
    return () => {
      window.clearTimeout(timer);
      motion.removeEventListener("change", motionChanged);
    };
  }, [scene.next]);

  useEffect(() => {
    if (!shouldFocus.current || scene.next) return;
    shouldFocus.current = false;
    if (document.activeElement !== shell.current) return;
    (scene.view === "recovery"
      ? backButton.current
      : forgotButton.current
    )?.focus();
  }, [scene.view, scene.next]);

  function show(view: AuthView) {
    if (submitting.current || leaving || scene.view === view) return;
    if (usernameInput.current) setUsername(usernameInput.current.value);
    if (passwordInput.current) passwordInput.current.value = "";
    setError(null);
    shouldFocus.current = true;
    // Move focus out before the outgoing scene becomes inert and aria-hidden.
    shell.current?.focus({ preventScroll: true });
    const immediate = window.matchMedia(
      "(prefers-reduced-motion: reduce)"
    ).matches;
    setScene((current) => (immediate ? { view } : { ...current, next: view }));
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (submitting.current || leaving || recovering) return;
    const form = new FormData(event.currentTarget);
    const password = String(form.get("password") ?? "");
    const validation = passwordError(password);
    if (validation) {
      setError(new Error(validation));
      return;
    }
    setUsername(text(form, "username"));
    setError(null);
    submitting.current = true;
    setBusy(true);
    try {
      if (setup) {
        await api.setup({
          username: text(form, "username"),
          password,
          setup_token: text(form, "setup_token"),
        });
      } else {
        await api.login({ username: text(form, "username"), password });
      }
      if (!mounted.current) return;
      refresh();
      navigate("/app", { replace: true });
    } catch (failure) {
      if (mounted.current) setError(failure);
    } finally {
      submitting.current = false;
      if (mounted.current) setBusy(false);
    }
  }

  if (status.authenticated) return <Navigate to="/app" replace />;
  if (setup && status.initialized) return <Navigate to="/login" replace />;
  if (!setup && !status.initialized) return <Navigate to="/setup" replace />;

  return (
    <div className="auth-layout">
      <aside className="auth-aside">
        {brand}
        <div>
          <span className="eyebrow select-none">
            {setup
              ? "A NEW WORKSHOP"
              : recovering
              ? "RESET PASSWORD"
              : "WELCOME BACK"}
          </span>
          <h1 className="select-none">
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
        <span className="mono select-none">
          NI—SOURCEBUCKET / PRIVATE ARCHIVE
        </span>
      </aside>
      <main className="auth-main">
        <div className="auth-topbar">
          <Link to="/" className="back-link">
            <ArrowLeft size={15} aria-hidden="true" />
            返回首页
          </Link>
          <ThemeSwitch compact />
        </div>
        <div className="auth-form auth-scene-shell" ref={shell} tabIndex={-1}>
          <section
            key={`${setup ? "setup" : "login"}-${scene.view}`}
            className={`auth-scene ${leaving ? "is-leaving" : "is-entering"}`}
            aria-labelledby={titleId}
            aria-hidden={leaving || undefined}
            inert={leaving}
            onAnimationEnd={(event) => {
              if (
                event.target === event.currentTarget &&
                event.animationName === "auth-scene-out"
              ) {
                setScene((current) =>
                  current.next ? { view: current.next } : current
                );
              }
            }}
          >
            {recovering ? (
              <>
                <button
                  ref={backButton}
                  type="button"
                  className="back-link auth-recovery-back"
                  onClick={() => show("login")}
                >
                  <ArrowLeft size={15} aria-hidden="true" />
                  返回登录
                </button>
                <span className="eyebrow select-none">RESET PASSWORD</span>
                <h2 id={titleId} className="select-none">
                  重置密码
                </h2>
                <CredentialRecovery />
              </>
            ) : (
              <>
                <span className="eyebrow select-none">
                  {setup ? "01 / INITIALIZE" : "ENTER THE ARCHIVE"}
                </span>
                <h2 id={titleId} className="select-none">
                  {setup ? "建立你的档案室" : "登录档案室"}
                </h2>
                <p>
                  {setup
                    ? "创建唯一管理员，初始化令牌从服务端启动日志或配置中获取"
                    : "使用管理员账号登录"}
                </p>
                {setup && (
                  <Notice>
                    初始化只开放一次，请保管好管理员密码与部署密钥
                  </Notice>
                )}
                <form
                  onSubmit={submit}
                  className="form-stack"
                  aria-busy={busy}
                  aria-describedby={error ? errorId : undefined}
                >
                  {setup && (
                    <Field label="初始化令牌">
                      <input
                        name="setup_token"
                        type="password"
                        autoComplete="off"
                        required
                        disabled={busy}
                      />
                    </Field>
                  )}
                  <Field label="用户名">
                    <input
                      ref={usernameInput}
                      name="username"
                      value={username}
                      onChange={(event) => setUsername(event.target.value)}
                      autoComplete="username"
                      required
                      maxLength={64}
                      disabled={busy}
                    />
                  </Field>
                  <Field label="密码">
                    <input
                      ref={passwordInput}
                      name="password"
                      type="password"
                      autoComplete={setup ? "new-password" : "current-password"}
                      required
                      disabled={busy}
                    />
                  </Field>
                  {Boolean(error) && (
                    <div id={errorId} className="auth-error">
                      <ErrorBox error={error} />
                    </div>
                  )}
                  <Submit busy={busy}>
                    {setup ? "完成初始化" : "安全登录"}
                    <ArrowRight size={17} aria-hidden="true" />
                  </Submit>
                </form>
                {!setup && (
                  <div className="auth-recovery">
                    <button
                      ref={forgotButton}
                      type="button"
                      className="auth-recovery-trigger"
                      onClick={() => show("recovery")}
                      disabled={busy}
                    >
                      忘记密码
                      <ArrowRight size={15} aria-hidden="true" />
                    </button>
                  </div>
                )}
              </>
            )}
          </section>
        </div>
      </main>
    </div>
  );
}
