import { afterEach, describe, expect, it } from "vitest";
import { conversationCopy, conversationLanguage } from "../src/display-copy.js";

const prompt = "运行 run-1 的「Run tests」节点失败了，帮我分析具体卡在哪里、原因是什么、需要谁做什么。";
const english = "Run run-1, node “Run tests”, failed. Help me see where it is stuck, why, and who needs to do what.";

describe("conversationCopy (#127)", () => {
  afterEach(() => {
    delete globalThis.window;
  });
  // The English UI's translator, as web/i18n.js installs it.
  const englishUI = () => {
    globalThis.window = { lfTranslate: (line) => (line === prompt ? english : line) };
  };

  it("keeps a Chinese conversation in Chinese under the English UI", () => {
    englishUI();
    const messages = [
      { role: "user", content: "评审出的问题要修" },
      { role: "assistant", content: "{}" },
    ];
    expect(conversationCopy(prompt, messages)).toBe(prompt);
  });

  it("translates for an English conversation", () => {
    englishUI();
    expect(conversationCopy(prompt, [{ role: "user", content: "fix the review findings" }])).toBe(english);
  });

  it("follows the UI language before the user has written anything", () => {
    englishUI();
    expect(conversationCopy(prompt, [])).toBe(english);
  });

  it("ignores messages the platform writes for the user", () => {
    const messages = [
      { role: "user", content: "please deploy it" },
      { role: "user", content: "已确认并执行 issues_save。请核对这条草稿的保存回执，继续完成原始请求；不要重复刚才的写入，下一项需要确认时提交草稿，全部完成时总结实际结果。" },
      { role: "user", content: "每天早上汇总", trigger: "cron" },
      { role: "user", content: "  " },
    ];
    expect(conversationLanguage(messages)).toBe("en");
  });

  it("reads a mixed message with Chinese as Chinese", () => {
    expect(conversationLanguage([{ role: "user", content: "PR #2 我已经合并了" }])).toBe("zh");
    expect(conversationLanguage([{ role: "user", content: "1 2 #3" }])).toBe("");
  });
});
