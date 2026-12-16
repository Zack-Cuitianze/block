// Local Magpie gateway (OpenAI-compatible). Override with MAGPIE_BASE_URL,
// MAGPIE_API_KEY and MAGPIE_MODEL.
export const MAGPIE_BASE_URL = (process.env.MAGPIE_BASE_URL || "http://127.0.0.1:3425/v1").replace(/\/+$/, "");
export const MAGPIE_MODEL = process.env.MAGPIE_MODEL || "codex/gpt-6-luna";

export function magpieHeaders() {
  return {
    "Content-Type": "application/json",
    Authorization: `Bearer ${process.env.MAGPIE_API_KEY || "magpie"}`,
  };
}

// One-shot chat completion; returns the trimmed reply text.
export async function magpieChat(prompt, { model = MAGPIE_MODEL, timeoutMs = 45_000 } = {}) {
  const response = await fetch(`${MAGPIE_BASE_URL}/chat/completions`, {
    method: "POST",
    redirect: "error",
    signal: AbortSignal.timeout(timeoutMs),
    headers: magpieHeaders(),
    body: JSON.stringify({ model, stream: false, messages: [{ role: "user", content: prompt }] }),
  });
  if (!response.ok) throw Error(`HTTP ${response.status}`);
  const data = await response.json();
  return String(data.choices?.[0]?.message?.content ?? "").trim();
}
