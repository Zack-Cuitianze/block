// Local Magpie gateway (OpenAI-compatible). Fixed on purpose: every local
// script (build titles, to-block review) uses this one endpoint and model.
export const MAGPIE_BASE_URL = "http://127.0.0.1:3425/v1";
export const MAGPIE_API_KEY = "magpie";
export const MAGPIE_MODEL = "codex/gpt-6-luna";

// One-shot chat completion; returns the trimmed reply text.
export async function magpieChat(prompt, { timeoutMs = 45_000 } = {}) {
  const response = await fetch(`${MAGPIE_BASE_URL}/chat/completions`, {
    method: "POST",
    redirect: "error",
    signal: AbortSignal.timeout(timeoutMs),
    headers: { "Content-Type": "application/json", Authorization: `Bearer ${MAGPIE_API_KEY}` },
    body: JSON.stringify({ model: MAGPIE_MODEL, stream: false, messages: [{ role: "user", content: prompt }] }),
  });
  if (!response.ok) throw Error(`HTTP ${response.status}`);
  const data = await response.json();
  return String(data.choices?.[0]?.message?.content ?? "").trim();
}
