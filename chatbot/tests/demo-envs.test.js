import { afterEach, expect, test, vi } from "vitest";
import { demoEnvRetentionText, liveDemoEnvCount } from "../src/demo-envs.js";

afterEach(() => vi.unstubAllGlobals());

test("retention text follows the list's rule", () => {
  expect(demoEnvRetentionText({ rule: "conversation" })).toBe("对话归档或删除前一直保留");
  const ttl = demoEnvRetentionText({ rule: "conversation_ttl", expiresAt: new Date(2026, 11, 24, 14, 5).toISOString() });
  expect(ttl).toMatch(/^12 月 24 日 14:05 自动销毁，重新部署会重新计时/);
  expect(demoEnvRetentionText({ rule: "conversation_ttl" })).toMatch(/到期自动销毁/);
  expect(demoEnvRetentionText({ rule: "requirement" })).toMatch(/需求结束/);
  expect(demoEnvRetentionText({ rule: "manual" })).toBe("只能手动销毁");
  expect(demoEnvRetentionText(undefined)).toBe("");
});

test("live demo environments are counted; a failed lookup counts none", async () => {
  const items = [{ status: "ready" }, { status: "deploying" }, { status: "failed" }, { status: "destroying" }, { status: "destroyed" }];
  vi.stubGlobal("fetch", vi.fn(async () => ({ ok: true, status: 200, json: async () => ({ items }) })));
  expect(await liveDemoEnvCount("s1")).toBe(3);
  vi.stubGlobal("fetch", vi.fn(async () => ({ ok: false, status: 500, json: async () => ({ error: "x" }) })));
  expect(await liveDemoEnvCount("s1")).toBe(0);
});
