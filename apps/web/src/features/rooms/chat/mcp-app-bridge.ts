import type { components } from "@linger/wire-contracts/teamhub-public/types";

/**
 * The host side of an MCP App: the sandboxed document it runs in, and the
 * hand-written JSON-RPC bridge between that document and this client.
 *
 * The resource HTML is the App author's document, so this module never rewrites
 * it beyond installing the host policy at the head of the document. Everything
 * the App can do is decided by the bridge: source-checked messages, a fixed
 * method allowlist, one tool call at a time, and no side effect from a
 * notification.
 */

/** The policy every App document runs under, host-owned and not configurable. */
export const mcpAppContentSecurityPolicy = [
  "default-src 'none'",
  "base-uri 'none'",
  "connect-src 'none'",
  "font-src data:",
  "form-action 'none'",
  "frame-src 'none'",
  "img-src data:",
  "media-src data:",
  "script-src 'unsafe-inline'",
  "style-src 'unsafe-inline'",
].join("; ");

const cspMetaAttribute = "Content-Security-Policy";

/**
 * Turns a resource's HTML into the document the frame loads: the host policy
 * becomes the head's first element, and the document states its own doctype.
 */
export function hostedMcpAppDocument(source: string): string {
  const parsed = new DOMParser().parseFromString(source, "text/html");
  // The App does not get to widen the policy it was given.
  for (const declared of parsed.querySelectorAll("meta[http-equiv]")) {
    if (
      declared.getAttribute("http-equiv")?.toLowerCase() ===
      cspMetaAttribute.toLowerCase()
    ) {
      declared.remove();
    }
  }
  const head =
    parsed.head ??
    parsed.documentElement.insertBefore(
      parsed.createElement("head"),
      parsed.documentElement.firstChild,
    );
  const policy = parsed.createElement("meta");
  policy.setAttribute("http-equiv", cspMetaAttribute);
  policy.setAttribute("content", mcpAppContentSecurityPolicy);
  head.prepend(policy);
  return `<!doctype html>\n${parsed.documentElement.outerHTML}`;
}

export type McpAppPhase =
  | "closed"
  | "ready"
  | "tearing_down"
  | "waiting_initialize"
  | "waiting_initialized";

/**
 * The tool's answer as TeamHub returned it: the generated contract keeps
 * content, structuredContent, and isError typed, and _meta plus vendor fields
 * travel through unchanged so an App can read what its server sent.
 */
export type McpAppToolResult = components["schemas"]["McpAppToolCallResult"];

export interface McpAppSize {
  height: number;
  width: number | null;
}

export interface McpAppBridgeOptions {
  /** The frame's window now; null while it is unmounted. */
  target: () => Window | null;
  /** Whether this viewer may act, as the server's App API decides. */
  interactive: boolean;
  toolInput: Record<string, unknown>;
  toolResult: McpAppToolResult;
  hostContext: () => Record<string, unknown>;
  callTool: (
    name: string,
    toolArguments: Record<string, unknown>,
    signal: AbortSignal,
  ) => Promise<McpAppToolResult>;
  insertDraft: (text: string) => boolean;
  onSize: (size: McpAppSize) => void;
  onPhase?: (phase: McpAppPhase) => void;
}

// MCP Apps is its own extension with its own protocol dates; the MCP core dates
// (2025-11-25 and earlier) say nothing about the UI handshake.
const knownProtocolVersions = ["2026-01-26"];
const defaultProtocolVersion = "2026-01-26";
const maximumFrameSize = 4000;

interface JsonRpcRequest {
  id: number | string;
  method: string;
  params?: unknown;
}

/**
 * Bridges one frame. The component owns the message listener and the frame
 * lifecycle; this class owns validation, handshake order, and the allowlist.
 */
export class McpAppBridge {
  #phase: McpAppPhase = "waiting_initialize";
  #epoch = 0;
  #toolCallAbort: AbortController | null = null;
  #toolCallInFlight = false;
  #options: McpAppBridgeOptions;

  constructor(options: McpAppBridgeOptions) {
    this.#options = options;
  }

  get phase() {
    return this.#phase;
  }

  /** Accepts one window message, if it came from this frame and is valid. */
  accept(event: MessageEvent) {
    if (this.#phase === "closed") return;
    if (!this.#options.target() || event.source !== this.#options.target()) {
      return;
    }
    const message = asRecord(event.data);
    if (!message || message.jsonrpc !== "2.0") return;
    const method = typeof message.method === "string" ? message.method : null;
    if (!method) return;
    if (!hasIdentifier(message)) {
      this.#acceptNotification(method, message.params);
      return;
    }
    void this.#acceptRequest({
      id: message.id as number | string,
      method,
      params: message.params,
    });
  }

  /** Tells the App about a theme or other host context change. */
  sendHostContext() {
    if (this.#phase !== "ready") return;
    this.#post({
      jsonrpc: "2.0",
      method: "ui/notifications/host-context-changed",
      params: this.#options.hostContext(),
    });
  }

  /** Stops the bridge for good; late results from the App are dropped. */
  close() {
    if (this.#phase === "closed") return;
    if (this.#phase === "ready" || this.#phase === "waiting_initialized") {
      this.#phase = "tearing_down";
      this.#post({
        jsonrpc: "2.0",
        id: "linger-teardown",
        method: "ui/resource-teardown",
        params: {},
      });
    }
    this.#epoch += 1;
    this.#phase = "closed";
    this.#toolCallAbort?.abort();
    this.#toolCallAbort = null;
    this.#toolCallInFlight = false;
    this.#options.onPhase?.("closed");
  }

  #acceptNotification(method: string, params: unknown) {
    if (method === "ui/notifications/initialized") {
      // A second initialized notification must not repeat the handshake.
      if (this.#phase !== "waiting_initialized") return;
      this.#phase = "ready";
      this.#options.onPhase?.(this.#phase);
      this.#post({
        jsonrpc: "2.0",
        method: "ui/notifications/tool-input",
        params: { arguments: this.#options.toolInput },
      });
      this.#post({
        jsonrpc: "2.0",
        method: "ui/notifications/tool-result",
        params: this.#options.toolResult,
      });
      return;
    }
    if (method === "ui/notifications/size-changed") {
      const size = asRecord(params);
      if (!size) return;
      const height = boundedSize(size.height);
      const width = boundedSize(size.width);
      if (height === null && width === null) return;
      this.#options.onSize({
        height: height ?? 0,
        width: width ?? null,
      });
    }
    // No other notification has an effect.
  }

  async #acceptRequest(request: JsonRpcRequest) {
    if (this.#phase === "closed" || this.#phase === "tearing_down") return;
    switch (request.method) {
      case "ui/initialize": {
        if (this.#phase !== "waiting_initialize") {
          // A sandboxed document's reload keeps the same WindowProxy and fires
          // no event before the new document's script runs, so this initialize
          // is the only sign of a new document. It therefore begins a new
          // session instead of being refused as a duplicate: the previous
          // session's in-flight call is aborted, and its late answer is dropped
          // by the epoch. A request that arrives before this new handshake
          // completes cannot act.
          this.#beginNewSession();
        }
        this.#phase = "waiting_initialized";
        this.#options.onPhase?.(this.#phase);
        this.#respond(request.id, {
          protocolVersion: protocolVersion(asRecord(request.params)),
          hostInfo: { name: "Linger", version: "1" },
          hostCapabilities: this.#options.interactive
            ? { message: { text: {} }, serverTools: { listChanged: false } }
            : {},
          hostContext: this.#options.hostContext(),
        });
        return;
      }
      case "tools/call": {
        await this.#callTool(request);
        return;
      }
      case "ui/message": {
        this.#insertMessage(request);
        return;
      }
      default:
        // Unsupported requests, including ui/update-model-context, ui/open-link,
        // and a resource read from inside the frame.
        this.#respondError(request.id, -32601, "Method not supported");
    }
  }

  async #callTool(request: JsonRpcRequest) {
    if (this.#phase !== "ready" || !this.#options.interactive) {
      this.#respondError(request.id, -32601, "Method not supported");
      return;
    }
    const params = asRecord(request.params);
    const name = typeof params?.name === "string" ? params.name : "";
    const toolArguments = params?.arguments ?? {};
    if (!name || !isRecord(toolArguments)) {
      this.#respondError(request.id, -32602, "Invalid params");
      return;
    }
    if (this.#toolCallInFlight) {
      this.#respondError(request.id, -32000, "Tool call already running");
      return;
    }
    const epoch = this.#epoch;
    const abort = new AbortController();
    this.#toolCallAbort = abort;
    this.#toolCallInFlight = true;
    try {
      const result = await this.#options.callTool(
        name,
        toolArguments,
        abort.signal,
      );
      if (epoch !== this.#epoch) return;
      // Hand the App the whole answer, _meta included: the server already
      // validated its shape, and the App knows fields this host does not.
      this.#respond(request.id, result);
    } catch {
      if (epoch !== this.#epoch) return;
      this.#respondError(request.id, -32000, "Tool call failed");
    } finally {
      if (epoch === this.#epoch) {
        this.#toolCallAbort = null;
        this.#toolCallInFlight = false;
      }
    }
  }

  #insertMessage(request: JsonRpcRequest) {
    if (this.#phase !== "ready" || !this.#options.interactive) {
      this.#respondError(request.id, -32601, "Method not supported");
      return;
    }
    const params = asRecord(request.params);
    const text = messageText(params);
    if (text === null) {
      this.#respondError(request.id, -32602, "Invalid params");
      return;
    }
    if (!this.#options.insertDraft(text)) {
      this.#respondError(request.id, -32000, "Draft unavailable");
      return;
    }
    this.#respond(request.id, {});
  }

  /**
   * Forgets the current document's session. No teardown is posted: the
   * WindowProxy now belongs to the new document, and a teardown would reach it
   * before its handshake.
   */
  #beginNewSession() {
    this.#epoch += 1;
    this.#toolCallAbort?.abort();
    this.#toolCallAbort = null;
    this.#toolCallInFlight = false;
    this.#phase = "waiting_initialize";
    this.#options.onPhase?.(this.#phase);
  }

  #respond(id: number | string, result: unknown) {
    this.#post({ jsonrpc: "2.0", id, result });
  }

  #respondError(id: number | string, code: number, message: string) {
    this.#post({ error: { code, message }, id, jsonrpc: "2.0" });
  }

  #post(message: unknown) {
    if (this.#phase === "closed") return;
    // The frame is sandboxed without same-origin, so its origin is opaque.
    this.#options.target()?.postMessage(message, "*");
  }
}

function protocolVersion(params: Record<string, unknown> | null) {
  const requested = params?.protocolVersion;
  return typeof requested === "string" &&
    knownProtocolVersions.includes(requested)
    ? requested
    : defaultProtocolVersion;
}

/** The joined text of a user message whose content is text parts only. */
/**
 * The text an App asks the current panel to draft. Only a plain user message of
 * text is carried: the host keeps the mention and the reading order, so any
 * richer part, and any field it cannot represent, is refused instead of dropped.
 */
function messageText(params: Record<string, unknown> | null) {
  if (!params || params.role !== "user") return null;
  for (const key of Object.keys(params)) {
    if (key !== "content" && key !== "role") return null;
  }
  const content = params.content;
  const parts = Array.isArray(content) ? content : [content];
  if (!parts.length) return null;
  const texts: string[] = [];
  for (const part of parts) {
    const record = asRecord(part);
    if (!record || record.type !== "text" || typeof record.text !== "string") {
      return null;
    }
    if (!record.text.trim()) return null;
    texts.push(record.text.trim());
  }
  return texts.join("\n");
}

function boundedSize(value: unknown) {
  if (typeof value !== "number" || !Number.isFinite(value) || value <= 0) {
    return null;
  }
  return Math.min(Math.ceil(value), maximumFrameSize);
}

function hasIdentifier(message: Record<string, unknown>) {
  const { id } = message;
  if (typeof id === "number") return Number.isFinite(id);
  return typeof id === "string" && id.length > 0;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return isRecord(value) ? value : null;
}
