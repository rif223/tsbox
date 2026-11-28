/**
 * @tsbox/core – basic functions of every script in a tsbox box.
 *
 * ```ts
 * import { call, keepAlive, on, script } from "@tsbox/core";
 * console.log("I am", script.name);
 * ```
 * SDKs (e.g. @tsbox/kv) build on `call` and `on`.
 * @module
 */
import { type HealthResult, transport } from "./transport.ts";

export { type HealthResult, SdkError } from "./transport.ts";

/** Name and (non-secret) parameters of this script. */
export const script: { readonly name: string; readonly params: unknown } = transport.script;

/** Calls a method of an SDK. Errors arrive as SdkError (code: not_found, permission_denied, …). */
export function call<T = unknown>(sdk: string, method: string, params?: unknown, timeoutMs?: number): Promise<T> {
  return transport.call(sdk, method, params, timeoutMs) as Promise<T>;
}

/** Subscribes to an SDK event. As long as a subscription exists, the script keeps running. Returns the unsubscribe function. */
export function on<T = unknown>(sdk: string, event: string, handler: (payload: T) => void): () => void {
  return transport.on(sdk, event, handler as (p: unknown) => void);
}

/** Keeps the script alive until the returned function is called (e.g. for services). */
export function keepAlive(): () => void {
  return transport.keepAlive();
}

/** Reports "ready" to the host (event ScriptReady). */
export function ready(): void {
  transport.ready();
}

/**
 * Registers the health check of this script. tsbox calls it regularly (default every 30 s) while the script
 * runs: returning nothing or `true` means healthy, `false`, a text (the reason) or an exception means a
 * failed check. After `retries` failed checks in a row (default 3) the script is "unhealthy"; with
 * `onUnhealthy: "restart"` tsbox ends it and the restart policy applies. A check that does not answer
 * within `timeout` (default 5 s) fails as well.
 *
 * ```ts
 * health(() => ws.connected || "websocket disconnected");
 * ```
 * The handler does not keep the script alive. A later call replaces it; the returned function removes it.
 */
export function health(check: () => HealthResult | Promise<HealthResult>): () => void {
  return transport.health(check);
}
