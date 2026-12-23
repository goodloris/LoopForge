// The shell sets the language before loading the chat app and reloads on a
// language change. Compose phrases with counts and names in that language.
export function isEnglishUI() {
  return globalThis.document?.documentElement?.dataset?.lang === "en";
}

export function uiText(chinese, english) {
  return isEnglishUI() ? english : chinese;
}

// English mode rewrites text in the DOM, but a textarea value is left as typed.
// Starter prompts are that value, so translate them before they are filled in.
// Text that joins a typed name with product copy is built the same way, so the
// name can be excluded from the DOM pass.
export function displayCopy(text) {
  if (typeof globalThis.window?.lfTranslate !== "function" || !text) return text;
  return String(text).split("\n").map((line) => window.lfTranslate(line)).join("\n");
}

// Messages the platform writes on the user's behalf, not the user's own words.
const PLATFORM_AUTHORED = /^已确认并执行 [a-z_]+。请核对这条草稿的保存回执/;

// conversationLanguage is the language of the user's latest own message:
// "zh" with any CJK character, "en" with Latin letters and no CJK, "" when
// the conversation has no such message yet. Scheduled and Bot triggers and
// the draft confirmation the client sends are not the user's own words.
export function conversationLanguage(messages) {
  for (let i = (messages || []).length - 1; i >= 0; i--) {
    const m = messages[i];
    const text = String(m?.content || "");
    if (m?.role !== "user" || m.trigger || !text.trim() || PLATFORM_AUTHORED.test(text)) continue;
    if (/[\u3400-\u9fff\uf900-\ufaff]/.test(text)) return "zh";
    if (/[A-Za-z]/.test(text)) return "en";
  }
  return "";
}

// conversationCopy is a prompt the client fills in for the user: in the
// language the user has been writing in, else in the UI language. The model
// answers in the language of the prompt, so a Chinese conversation under an
// English UI must not get an English prompt (#127).
export function conversationCopy(text, messages) {
  switch (conversationLanguage(messages)) {
    case "zh":
      return text;
    case "en":
      return typeof globalThis.window?.lfTranslate === "function" ? displayCopy(text) : text;
    default:
      return displayCopy(text);
  }
}

export function displayProjectName(id, name) {
  return id === "welcome" && name === "Loopool 体验项目" ? displayCopy(name) : name;
}
