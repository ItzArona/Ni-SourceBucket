import { describe, expect, it } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { ShieldCheck } from "lucide-react";
import { ArchiveInspector } from "./components/ArchiveInspector";
import { CredentialRecovery } from "./components/CredentialRecovery";
import { Disclosure } from "./components/Disclosure";
import { ProjectIconPicker } from "./components/ProjectIconPicker";
import { ErrorBox, Notice } from "./ui";

function attribute(html: string, name: string) {
  return html.match(new RegExp(` ${name}="([^"]+)"`))?.[1];
}

describe("shared custom controls", () => {
  it("connects a single disclosure button to an inert collapsed panel", () => {
    const html = renderToStaticMarkup(
      <Disclosure title="Help">
        <a href="/help">Read help</a>
      </Disclosure>
    );
    const panelId = attribute(html, "aria-controls");
    const triggerId = attribute(html, "aria-labelledby");
    expect(panelId).toBeTruthy();
    expect(triggerId).toBeTruthy();
    expect(html).toContain(`id="${panelId}"`);
    expect(html).toContain(`id="${triggerId}"`);
    expect(html).toContain('aria-expanded="false"');
    expect(html).toContain('aria-hidden="true" inert=""');
    expect(html.match(/<button\b/g)).toHaveLength(1);
    expect(html).toContain('type="button"');
    expect(html).not.toMatch(/<(details|summary)\b/);
  });

  it("makes an initially expanded panel accessible without inert", () => {
    const html = renderToStaticMarkup(
      <Disclosure title="Help" defaultOpen>
        Content
      </Disclosure>
    );
    expect(html).toContain('data-open="true"');
    expect(html).toContain('aria-expanded="true"');
    expect(html).toContain('aria-hidden="false"');
    expect(html).not.toContain('inert=""');
  });

  it("gives sibling disclosures independent panel identifiers", () => {
    const html = renderToStaticMarkup(
      <>
        <Disclosure title="One">One</Disclosure>
        <Disclosure title="Two">Two</Disclosure>
      </>
    );
    const ids = [...html.matchAll(/ aria-controls="([^"]+)"/g)].map(
      (match) => match[1]
    );
    expect(ids).toHaveLength(2);
    expect(new Set(ids).size).toBe(2);
  });

  it("presents standalone recovery instructions without another disclosure or form", () => {
    const html = renderToStaticMarkup(<CredentialRecovery />);
    expect(html).toContain("重置密码首先需要服务器控制能力");
    expect(html).toContain("NSB_RESET_ADMIN_PASS");
    expect(html).toContain("NSB_RESET_ADMIN_USER");
    expect(html).not.toMatch(/<(details|summary|input|textarea|pre|button)\b/);
    expect(html).not.toContain("disclosure-trigger");
    expect(html).not.toContain("网页不接收");
    expect(html).not.toContain("不会删除项目文件");
  });

  it("places the requested notice icon outside the text flow without a duplicate icon", () => {
    const html = renderToStaticMarkup(
      <Notice icon={<ShieldCheck />}>Information</Notice>
    );
    expect(html.match(/<svg\b/g)).toHaveLength(1);
    expect(html).toContain('class="notice-icon" aria-hidden="true"');
    expect(html).toContain('class="notice-content">Information</div>');
    expect(html).toContain("lucide-shield-check");
  });

  it("announces only the real translated error without a heading or automatic login link", () => {
    const html = renderToStaticMarkup(
      <ErrorBox error={new Error("invalid credentials")} />
    );
    expect(html).toContain('role="alert" aria-atomic="true"');
    expect(html).toContain('class="notice-icon" aria-hidden="true"');
    expect(html).toContain('class="notice-content">身份信息无效</div>');
    expect(html).not.toContain("<strong");
    expect(html).not.toContain("<a ");
    expect(html).not.toContain("重新登录");
    expect(html).not.toContain("这次没有顺利完成");
  });

  it("keeps a labelled hidden archive input behind the custom upload surface", () => {
    const html = renderToStaticMarkup(
      <ArchiveInspector onApply={() => undefined} />
    );
    const inputId = attribute(html, "id");
    expect(inputId).toBeTruthy();
    expect(html).toContain(`for="${inputId}"`);
    expect(html).toContain('class="visually-hidden" type="file"');
    expect(html).toContain('accept=".jar,.zip,.mrpack"');
    expect(html).toContain('class="archive-picker-target"');
    expect(html).toContain('class="button secondary" disabled=""');
  });

  it("does not add another file picker when the publishing flow supplies the file", () => {
    const file = new File(["fixture"], "fixture.jar");
    const html = renderToStaticMarkup(
      <ArchiveInspector file={file} onApply={() => undefined} />
    );
    expect(html).not.toContain('type="file"');
    expect(html).not.toContain('class="archive-picker-target"');
    expect(html).toContain('class="button secondary"');
    expect(html).not.toContain('disabled=""');
  });

  it("uses the defined icon layout hooks instead of unstyled inline title and help text", () => {
    const html = renderToStaticMarkup(
      <ProjectIconPicker value="" type="datapack" onChange={() => undefined} />
    );
    expect(html).toContain("project-icon-preview");
    expect(html).toContain('class="project-icon-controls"');
    expect(html).toContain('class="project-icon-hint"');
    expect(html).toContain('class="project-icon-buttons"');
    expect(html).toContain('class="visually-hidden" type="file"');
    expect(html).not.toContain("project-icon-field-info");
  });
});
