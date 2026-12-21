import React from "react";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, test, vi } from "vitest";
import PreviewEnvsPanel, { previewDeployBody, previewEnvDestroyLabel, previewEnvDirectURL, previewEnvsBusy, previewModeLabel } from "../src/PreviewEnvsPanel.jsx";

const access = { notes: [{ text: "后台 admin / " }, { variable: "DEMO_PASSWORD", value: "pw-1" }], variables: [{ name: "DEMO_PASSWORD", value: "pw-1" }] };
const ready = { id: "pe-1", repositoryId: "app", status: "ready", sha: "0123456789abcdef", branch: "feature", url: "http://pe-1.example:8088", canOpen: true, access };

function mockFetch(routes) {
  const calls = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path, options = {}) => {
      const method = options.method || "GET";
      calls.push(`${method} ${path}`);
      const answer = routes[`${method} ${path}`];
      const [status, body] = typeof answer === "function" ? answer() : answer || [404, { error: "nope" }];
      return { ok: status < 300, status, json: async () => body };
    }),
  );
  return calls;
}

afterEach(() => vi.unstubAllGlobals());

test("lists environments with their access notes and deploys", async () => {
  let items = [ready];
  const calls = mockFetch({
    "GET /api/assistant/sessions/conv-1/preview-envs": () => [200, { enabled: true, items }],
    "POST /api/assistant/sessions/conv-1/preview-envs": () => {
      items = [{ ...ready, status: "deploying" }];
      return [202, { items, skipped: ["- lib：已跳过，提交 abc 中没有 .loopool/preview/compose.yaml"] }];
    },
  });
  render(<PreviewEnvsPanel sessionId="conv-1" workspaceRunId="ws-1" />);
  // The note's text is shown; the value is masked and copied by its button.
  expect(await screen.findByText("后台 admin /")).toBeInTheDocument();
  expect(screen.queryByText("pw-1")).toBeNull();
  const writeText = vi.fn();
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  fireEvent.click(screen.getByRole("button", { name: "复制 DEMO_PASSWORD" }));
  expect(writeText).toHaveBeenCalledWith("pw-1");
  expect(screen.queryByText(/管理员账号/)).toBeNull();
  expect(screen.getByText("01234567")).toBeInTheDocument();
  expect(screen.getByText("可访问")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "打开" })).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "部署" }));
  expect(await screen.findByText(/已开始部署 1 个演示环境/)).toBeInTheDocument();
  expect(screen.getByText(/lib：已跳过/)).toBeInTheDocument();
  await waitFor(() => expect(screen.getByText("部署中")).toBeInTheDocument());
  expect(calls).toContain("POST /api/assistant/sessions/conv-1/preview-envs");
});

test("shows why publishing is unavailable and hides writes when read-only", async () => {
  mockFetch({ "GET /api/assistant/sessions/conv-2/preview-envs": [200, { enabled: false, reason: "Compose 预览环境未启用：缺少 X", items: [] }] });
  const { unmount } = render(<PreviewEnvsPanel sessionId="conv-2" workspaceRunId="ws" />);
  expect(await screen.findByText("Compose 预览环境未启用：缺少 X")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "部署" })).toBeDisabled();
  unmount();
  mockFetch({ "GET /api/assistant/sessions/conv-3/preview-envs": [200, { enabled: true, items: [{ ...ready, canOpen: false, access: undefined }] }] });
  render(<PreviewEnvsPanel sessionId="conv-3" workspaceRunId="ws" readOnly />);
  expect(await screen.findByText("可访问")).toBeInTheDocument();
  expect(screen.queryByText("访问说明")).toBeNull();
  expect(screen.queryByRole("button", { name: "打开" })).toBeNull();
  expect(screen.queryByRole("button", { name: "部署" })).toBeNull();
  expect(screen.queryByRole("button", { name: "销毁" })).toBeNull();
});

test("reports a refused publish and destroys after confirmation", async () => {
  const calls = mockFetch({
    "GET /api/assistant/sessions/conv-4/preview-envs": [200, { enabled: true, items: [ready] }],
    "POST /api/assistant/sessions/conv-4/preview-envs": [409, { error: "预览环境 pe-1 正在部署，完成后再发布" }],
    "DELETE /api/preview-envs/pe-1": [202, { ...ready, status: "destroying" }],
  });
  render(<PreviewEnvsPanel sessionId="conv-4" workspaceRunId="ws" />);
  await screen.findByText("可访问");
  fireEvent.click(screen.getByRole("button", { name: "部署" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("正在部署");
  fireEvent.click(screen.getByRole("button", { name: "销毁" }));
  await act(async () => fireEvent.click(screen.getByRole("button", { name: "确认销毁" })));
  await waitFor(() => expect(calls).toContain("DELETE /api/preview-envs/pe-1"));
});

test("polls only while an environment is changing and offers destroy by state", () => {
  expect(previewEnvsBusy([{ status: "ready" }])).toBe(false);
  expect(previewEnvsBusy([{ status: "deploying" }])).toBe(true);
  const now = Date.parse("2026-11-30T12:00:00Z");
  expect(previewEnvDestroyLabel({ status: "failed" }, now)).toBe("销毁");
  expect(previewEnvDestroyLabel({ status: "destroying", lastError: "x" }, now)).toBe("重试销毁");
  expect(previewEnvDestroyLabel({ status: "deploying", updatedAt: "2026-11-30T11:59:00Z" }, now)).toBe("");
  expect(previewEnvDestroyLabel({ status: "deploying", updatedAt: "2026-11-30T10:00:00Z" }, now)).toBe("销毁");
  expect(previewEnvDestroyLabel({ status: "destroyed" }, now)).toBe("");
});

test("the side panel offers a 演示 tab that opens the conversation's environments", async () => {
  mockFetch({ "GET /api/assistant/sessions/s1/preview-envs": [200, { enabled: true, items: [ready] }] });
  const { default: ArtifactPanel } = await import("../src/ArtifactPanel.jsx");
  const onViewChange = vi.fn();
  const chat = { session: { id: "s1", projectId: "p1" }, projectId: "p1", projects: [] };
  const panel = (view) => (
    <div className="chat-shell">
      <ArtifactPanel artifacts={[]} runs={[]} selected={null} setSelected={vi.fn()} chat={chat} onClose={vi.fn()} open view={view} onViewChange={onViewChange} workspaceRunId="ws" />
    </div>
  );
  const { rerender } = render(panel("artifacts"));
  fireEvent.click(screen.getByRole("tab", { name: /演示/ }));
  expect(onViewChange).toHaveBeenCalledWith("preview");
  rerender(panel("preview"));
  expect(await screen.findByText("后台 admin /")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "部署" })).toBeEnabled();
});

test("asks which pushed branch to publish and resends with it", async () => {
  const bodies = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path, options = {}) => {
      if ((options.method || "GET") === "GET") return { ok: true, status: 200, json: async () => ({ enabled: true, items: [] }) };
      bodies.push(options.body);
      if (bodies.length === 1)
        return { ok: false, status: 422, json: async () => ({ error: "多个已推送分支", code: "branch_choice", choices: [{ repositoryId: "r", name: "app", branches: ["base", "feature"] }] }) };
      return { ok: true, status: 202, json: async () => ({ items: [{ ...ready, status: "deploying", branch: "feature" }] }) };
    }),
  );
  render(<PreviewEnvsPanel sessionId="conv-5" workspaceRunId="ws" />);
  await screen.findByText(/还没有演示环境/);
  fireEvent.click(screen.getByRole("button", { name: "部署" }));
  expect(await screen.findByRole("radiogroup", { name: "app 要部署的分支" })).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
  // One ambiguous repository publishes on the click.
  fireEvent.click(screen.getByRole("radio", { name: "feature" }));
  expect(await screen.findByText(/已开始部署 1 个演示环境/)).toBeInTheDocument();
  expect(bodies).toEqual(["{}", '{"branches":{"r":"feature"}}']);
});

test("groups branch candidates by repository and sends one branch per repository", async () => {
  const bodies = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path, options = {}) => {
      if ((options.method || "GET") === "GET") return { ok: true, status: 200, json: async () => ({ enabled: true, items: [] }) };
      bodies.push(options.body);
      if (bodies.length === 1)
        return {
          ok: false,
          status: 422,
          json: async () => ({
            error: "多个已推送分支",
            code: "branch_choice",
            choices: [
              { repositoryId: "web", name: "web", branches: ["feat-a", "feat-b"] },
              { repositoryId: "api", name: "api", branches: ["feat-a", "fix-c"] },
            ],
          }),
        };
      return { ok: true, status: 202, json: async () => ({ items: [{ ...ready, status: "deploying" }, { ...ready, id: "pe-2", status: "deploying" }] }) };
    }),
  );
  render(<PreviewEnvsPanel sessionId="conv-6" workspaceRunId="ws" />);
  await screen.findByText(/还没有演示环境/);
  fireEvent.click(screen.getByRole("button", { name: "部署" }));
  const web = await screen.findByRole("radiogroup", { name: "web 要部署的分支" });
  const api = screen.getByRole("radiogroup", { name: "api 要部署的分支" });
  const publish = screen.getByRole("button", { name: "部署所选分支" });
  expect(publish).toBeDisabled();
  fireEvent.click(within(web).getByRole("radio", { name: "feat-b" }));
  expect(within(web).getByRole("radio", { name: "feat-b" })).toHaveAttribute("aria-checked", "true");
  expect(bodies).toHaveLength(1); // nothing sent until every repository has a branch
  expect(publish).toBeDisabled();
  fireEvent.click(within(api).getByRole("radio", { name: "feat-a" }));
  fireEvent.click(publish);
  expect(await screen.findByText(/已开始部署 2 个演示环境/)).toBeInTheDocument();
  expect(JSON.parse(bodies[1])).toEqual({ branches: { web: "feat-b", api: "feat-a" } });
});

test("previewModeLabel names the conversation's credential choice", () => {
  expect(previewModeLabel("none")).toBe("不注入凭据");
  expect(previewModeLabel("default", null, [])).toBe("仓库默认（未设置）");
  expect(previewModeLabel("default", null, [{ repositoryName: "web", credential: { name: "demo" } }])).toBe("仓库默认（web：demo）");
  expect(previewModeLabel("credential", { name: "北包包", disabled: true })).toBe("北包包（已停用）");
});

test("previewDeployBody keeps only chosen branches", () => {
  expect(previewDeployBody(null)).toEqual({});
  expect(previewDeployBody({ web: "feat", api: "" })).toEqual({ branches: { web: "feat" } });
});

test("links the URL directly while public access is on", async () => {
  mockFetch({ "GET /api/assistant/sessions/conv-pub/preview-envs": [200, { enabled: true, public: true, items: [ready] }] });
  render(<PreviewEnvsPanel sessionId="conv-pub" workspaceRunId="ws" />);
  const link = await screen.findByRole("link", { name: "http://pe-1.example:8088" });
  expect(link).toHaveAttribute("href", "http://pe-1.example:8088/");
  expect(link).toHaveAttribute("rel", "noopener noreferrer");
  expect(screen.getByRole("button", { name: "复制演示环境链接" })).toBeInTheDocument();
  expect(previewEnvDirectURL(ready, false)).toBe("");
  expect(previewEnvDirectURL({ ...ready, status: "deploying" }, true)).toBe("");
  expect(previewEnvDirectURL({ ...ready, url: "javascript:x" }, true)).toBe("");
});

test("the conversation creator chooses the preview credential and the card shows what was injected", async () => {
  let choice = null;
  const calls = mockFetch({
    "GET /api/assistant/sessions/conv-c/preview-envs": () => [200, {
      enabled: true, canSelectCredential: true, egress: false, previewCredential: choice, previewCredentialMode: choice ? "credential" : "default",
      repositoryCredentials: [{ repositoryId: "app", repositoryName: "app", credential: { id: "cred-old", name: "旧凭据" } }],
      items: [{ ...ready, credential: { id: "cred-old", name: "旧凭据", variables: ["A"] }, deployedByName: "张三", credentialStale: !!choice }],
    }],
    "GET /api/projects/proj-1/credentials": [200, { credentials: [
      { id: "cred-1", name: "北包包", kind: "env-file", variables: ["API_KEY", "DB_URL"] },
      { id: "cred-2", name: "停用的", kind: "token", variables: ["T"], disabled: true },
    ] }],
    "PUT /api/assistant/sessions/conv-c/preview-credential": () => {
      choice = { id: "cred-1", name: "北包包", variables: ["API_KEY", "DB_URL"] };
      return [200, { previewCredentialId: "cred-1" }];
    },
  });
  render(<PreviewEnvsPanel sessionId="conv-c" projectId="proj-1" workspaceRunId="ws" />);
  expect(await screen.findByText("旧凭据")).toBeInTheDocument();
  expect(screen.getByText(/由 张三 部署/)).toBeInTheDocument();
  const select = await screen.findByRole("combobox", { name: "演示环境凭据" });
  await waitFor(() => expect(select).toBeEnabled());
  // New conversations use each repository's default.
  expect(select).toHaveValue("");
  expect(screen.getByRole("option", { name: "仓库默认（app：旧凭据）" })).toBeInTheDocument();
  expect(screen.getByRole("option", { name: "不注入凭据" })).toHaveValue("none");
  expect(screen.getByRole("option", { name: /停用的/ })).toBeDisabled();
  fireEvent.change(select, { target: { value: "cred-1" } });
  await waitFor(() => expect(calls).toContain("PUT /api/assistant/sessions/conv-c/preview-credential"));
  expect(await screen.findByText("凭据已变更，重新部署后生效")).toBeInTheDocument();
  expect(screen.getByText(/演示主机关闭了出站/)).toBeInTheDocument();
});

test("others see the preview credential read-only", async () => {
  mockFetch({
    "GET /api/assistant/sessions/conv-o/preview-envs": [200, { enabled: true, items: [], previewCredentialMode: "credential", previewCredential: { id: "c", name: "北包包" }, canSelectCredential: false }],
  });
  render(<PreviewEnvsPanel sessionId="conv-o" projectId="proj-1" workspaceRunId="ws" />);
  expect(await screen.findByText("凭据：北包包")).toBeInTheDocument();
  expect(screen.queryByRole("combobox", { name: "演示环境凭据" })).toBeNull();
});

test("cards say how long a demo environment stays", async () => {
  mockFetch({
    "GET /api/assistant/sessions/conv-keep/preview-envs": [
      200,
      {
        enabled: true,
        items: [ready, { ...ready, id: "pe-gone", repositoryId: "old", status: "destroyed", canOpen: false }],
        retention: { "pe-1": { rule: "conversation" }, "pe-gone": { rule: "conversation" } },
      },
    ],
  });
  render(<PreviewEnvsPanel sessionId="conv-keep" workspaceRunId="ws-1" />);
  const card = (await screen.findByText("后台 admin /")).closest("article");
  // A destroyed environment shows no access notes.
  expect(screen.getAllByText("后台 admin /")).toHaveLength(1);
  expect(within(card).getByText("对话归档或删除前一直保留")).toBeInTheDocument();
  // A destroyed environment has nothing left to keep.
  expect(screen.getAllByText("对话归档或删除前一直保留")).toHaveLength(1);
});
