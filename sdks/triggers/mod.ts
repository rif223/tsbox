/**
 * @tsbox/triggers – send messages to queues (the consumer side is `export default { queue(batch) }`).
 *
 * ```ts
 * import { queue } from "@tsbox/triggers";
 * await queue("jobs").send({ user: 42 });                       // tsbox.json triggers.queues.produce: ["jobs"]
 * await queue("jobs").sendBatch([{ body: 1 }, { body: 2, delaySeconds: 60 }]);
 * ```
 * Only queues of the box's produce list in its own namespace (tenant, else project) are reachable.
 * Limits: 128 KiB per message (JSON), 100 messages and 256 KiB per call, 10000 messages per queue.
 * @module
 */
import { call } from "@tsbox/core";

export interface SendOptions {
  /** Delivery not before this many seconds (at most 12 h). */
  delaySeconds?: number;
}

export interface Queue {
  send(body: unknown, opts?: SendOptions): Promise<void>;
  sendBatch(messages: { body: unknown; delaySeconds?: number }[]): Promise<void>;
}

/** A queue of the produce list. */
export function queue(name: string): Queue {
  return {
    async send(body, opts) {
      await call("triggers", "send", { queue: name, messages: [{ body, delaySeconds: opts?.delaySeconds ?? 0 }] });
    },
    async sendBatch(messages) {
      await call("triggers", "send", {
        queue: name,
        messages: messages.map((m) => ({ body: m.body, delaySeconds: m.delaySeconds ?? 0 })),
      });
    },
  };
}
