import { describe, expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { AuthPage } from "./components/AuthPage";
import { CredentialRecovery } from "./components/CredentialRecovery";

function renderAuth(setup = false) {
  return renderToStaticMarkup(
    <MemoryRouter>
      <AuthPage
        setup={setup}
        status={{ initialized: !setup, authenticated: false }}
        refresh={vi.fn()}
        brand={<span>archive brand</span>}
      />
    </MemoryRouter>
  );
}

describe("authentication scenes", () => {
  it("renders one login form and the concise recovery entry without recovery instructions", () => {
    const html = renderAuth();
    expect(html.match(/<form\b/g)).toHaveLength(1);
    expect(html).toContain("忘记密码");
    expect(html).toContain("archive brand");
    expect(html).not.toContain("<details");
    expect(html).not.toContain("aria-expanded");
    expect(html).not.toContain("NSB_RESET_ADMIN");
    expect(html).not.toContain("忘记管理员");
    expect(html).not.toContain("重新登录");
    expect(html).not.toContain("这次没有顺利完成");
  });

  it("keeps initialization separate from password recovery", () => {
    const html = renderAuth(true);
    expect(html.match(/<form\b/g)).toHaveLength(1);
    expect(html).toContain('name="setup_token"');
    expect(html).toContain('autoComplete="new-password"');
    expect(html).not.toContain("忘记密码");
    expect(html).not.toContain("NSB_RESET_ADMIN");
  });

  it("gives only the real startup recovery procedure, not another form or disclosure", () => {
    const html = renderToStaticMarkup(<CredentialRecovery />);
    expect(html).toContain("重置密码首先需要服务器控制能力");
    expect(html).toContain("NSB_RESET_ADMIN_PASS");
    expect(html).toContain("NSB_RESET_ADMIN_USER");
    expect(html).toContain("进程环境变量优先");
    expect(html).toContain("再次重启");
    expect(html).not.toContain("<input");
    expect(html).not.toContain("<details");
    expect(html).not.toContain("<pre");
    expect(html).not.toContain("NSB_INIT_ADMIN");
    expect(html).not.toContain("网页不接收");
    expect(html).not.toContain("不会删除项目文件");
  });
});
