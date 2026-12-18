// Global error-reporting bus (LEN-242): mutation failures anywhere in the
// app surface a snackbar instead of dying silently. The MutationCache in
// providers.tsx reports automatically for every useMutation without its
// own onError; fire-and-forget promise chains (.then without .catch) call
// reportError directly from their catch.
//
// A bus rather than a context so non-React code (lib/api.ts promise
// chains) can report without threading hooks through every layer.

type Listener = (message: string) => void;

const listeners = new Set<Listener>();

// Same-message dedupe window: a burst of identical failures (e.g. a
// broken backend producing one error per keystroke-driven mutation)
// collapses into one visible snackbar instead of a strobe.
const recentReports = new Map<string, number>();
const DEDUPE_WINDOW_MS = 4000;

export function reportError(message: string): void {
  const text = message.trim() || "Something went wrong — try again";
  const now = Date.now();
  const last = recentReports.get(text);
  if (last != null && now - last < DEDUPE_WINDOW_MS) return;
  recentReports.set(text, now);
  for (const cb of listeners) cb(text);
}

export function subscribeErrorReports(cb: Listener): () => void {
  listeners.add(cb);
  return () => listeners.delete(cb);
}

// displayMessage shapes an unknown thrown value for the snackbar —
// ApiError messages are already human-readable; anything else falls back
// to the generic text rather than leaking "[object Object]".
export function displayMessage(err: unknown): string {
  if (err instanceof Error && err.message.trim()) {
    // Browser network-failure artifacts ("Failed to fetch" et al.) say
    // nothing a user can act on — translate them into the honest version.
    if (/^(failed to fetch|networkerror|load failed)/i.test(err.message)) {
      return "Couldn't reach the server — check your connection and try again";
    }
    return err.message;
  }
  return "Something went wrong — try again";
}
