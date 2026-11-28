// @vitest-environment jsdom

import { describe, expect, it, vi } from "vitest";

import {
  hostedMcpAppDocument,
  McpAppBridge,
  mcpAppContentSecurityPolicy,
  type McpAppBridgeOptions,
  type McpAppToolResult,
} from "./mcp-app-bridge";

type ToolHandler = (
  name: string,
  toolArguments: Record<string, unknown>,
  signal: AbortSignal,
) => Promise<McpAppToolResult>;

function createHarness(overrides: Partial<McpAppBridgeOptions> = {}) {
  const posted: Array<Record<string, unknown>> = [];
  const frame = {
    postMessage: (message: unknown) => {
      posted.push(message as Record<string, unknown>);
    },
  } as unknown as Window;
  const callTool =
    overrides.callTool ??
    vi.fn<ToolHandler>(async () => ({
      content: [{ text: "ok", type: "text" }],
    }));
  const insertDraft = overrides.insertDraft ?? vi.fn(() => true);
  const bridge = new McpAppBridge({
    callTool,
    hostContext: () => ({ theme: "light" }),
    insertDraft,
    interactive: true,
    onSize: vi.fn(),
    target: () => frame,
    toolInput: { query: "hello" },
    toolResult: { content: [{ text: "result", type: "text" }] },
    ...overrides,
  });
  const send = (data: unknown, source: Window | null = frame) =>
    // Node's MessageEvent only accepts a MessagePort as source, so the test
    // stands in with the shape the bridge reads.
    bridge.accept({ data, source } as unknown as MessageEvent);
  const handshake = () => {
    send({ id: 1, jsonrpc: "2.0", method: "ui/initialize", params: {} });
    send({ jsonrpc: "2.0", method: "ui/notifications/initialized" });
  };
  return { bridge, callTool, insertDraft, posted, send, handshake, frame };
}

describe("hostedMcpAppDocument", () => {
  it("states its doctype and puts the host policy first in the head", () => {
    const document_ = hostedMcpAppDocument(
      "<html><head><title>App</title></head><body><p>hi</p></body></html>",
    );
    expect(document_.startsWith("<!doctype html>")).toBe(true);
    const parsed = new DOMParser().parseFromString(document_, "text/html");
    const first = parsed.head.firstElementChild;
    expect(first?.tagName).toBe("META");
    expect(first?.getAttribute("http-equiv")).toBe("Content-Security-Policy");
    expect(first?.getAttribute("content")).toBe(mcpAppContentSecurityPolicy);
    expect(parsed.querySelector("p")?.textContent).toBe("hi");
  });

  it("does not keep a policy the App declared itself", () => {
    const document_ = hostedMcpAppDocument(
      '<head><meta http-equiv="content-security-policy" content="default-src *"></head><body></body>',
    );
    const parsed = new DOMParser().parseFromString(document_, "text/html");
    const policies = parsed.querySelectorAll(
      'meta[http-equiv="Content-Security-Policy"]',
    );
    expect(policies).toHaveLength(1);
    expect(policies[0]?.getAttribute("content")).toBe(
      mcpAppContentSecurityPolicy,
    );
    expect(mcpAppContentSecurityPolicy).toContain("connect-src 'none'");
    expect(mcpAppContentSecurityPolicy).toContain("frame-src 'none'");
    expect(mcpAppContentSecurityPolicy).toContain("form-action 'none'");
  });

  it("adds a head when the resource has none", () => {
    const parsed = new DOMParser().parseFromString(
      hostedMcpAppDocument("<body><p>bare</p></body>"),
      "text/html",
    );
    expect(parsed.head.firstElementChild?.tagName).toBe("META");
    expect(parsed.body.textContent).toBe("bare");
  });
});

describe("McpAppBridge handshake", () => {
  it("answers initialize with the host's capabilities and reads only once", () => {
    const { posted, send, bridge } = createHarness();
    send({ id: 7, jsonrpc: "2.0", method: "ui/initialize", params: {} });
    expect(bridge.phase).toBe("waiting_initialized");
    expect(posted[0]).toMatchObject({
      id: 7,
      result: {
        hostCapabilities: {
          message: { text: {} },
          serverTools: { listChanged: false },
        },
        hostContext: { theme: "light" },
        protocolVersion: "2026-01-26",
      },
    });
  });

  it("sends tool input then tool result once, after initialized", () => {
    const { posted, send, handshake } = createHarness();
    handshake();
    const methods = posted
      .filter((message) => typeof message.method === "string")
      .map((message) => message.method);
    expect(methods).toEqual([
      "ui/notifications/tool-input",
      "ui/notifications/tool-result",
    ]);
    send({ jsonrpc: "2.0", method: "ui/notifications/initialized" });
    expect(
      posted.filter(
        (message) => message.method === "ui/notifications/tool-result",
      ),
    ).toHaveLength(1);
  });

  it("a passive viewer gets no capabilities and cannot act", async () => {
    const { posted, send, insertDraft } = createHarness({ interactive: false });
    send({ id: 1, jsonrpc: "2.0", method: "ui/initialize", params: {} });
    expect(posted[0]).toMatchObject({ result: { hostCapabilities: {} } });
    send({ jsonrpc: "2.0", method: "ui/notifications/initialized" });
    send({
      id: 2,
      jsonrpc: "2.0",
      method: "tools/call",
      params: { arguments: {}, name: "write" },
    });
    send({
      id: 3,
      jsonrpc: "2.0",
      method: "ui/message",
      params: { content: [{ text: "hi", type: "text" }], role: "user" },
    });
    await Promise.resolve();
    expect(insertDraft).not.toHaveBeenCalled();
    expect(posted.filter((message) => message.id === 2)).toEqual([
      {
        error: { code: -32601, message: "Method not supported" },
        id: 2,
        jsonrpc: "2.0",
      },
    ]);
    expect(posted.filter((message) => message.id === 3)).toEqual([
      {
        error: { code: -32601, message: "Method not supported" },
        id: 3,
        jsonrpc: "2.0",
      },
    ]);
  });

  it("starts a new session when the document handshakes again", () => {
    const { posted, send, handshake } = createHarness();
    handshake();
    send({ id: 2, jsonrpc: "2.0", method: "ui/initialize", params: {} });
    // A reloaded document keeps the same WindowProxy, so its initialize is the
    // only signal that this is a new document.
    expect(posted.find((message) => message.id === 2)).toMatchObject({
      result: { protocolVersion: "2026-01-26" },
    });
    expect(posted.some((message) => message.id === 2 && message.error)).toBe(
      false,
    );
    const before = posted.length;
    send({ jsonrpc: "2.0", method: "ui/notifications/initialized" });
    expect(
      posted
        .slice(before)
        .filter((message) => typeof message.method === "string")
        .map((message) => message.method),
    ).toEqual(["ui/notifications/tool-input", "ui/notifications/tool-result"]);
  });

  it("aborts a call in flight when the document reloads", async () => {
    let release: ((value: McpAppToolResult) => void) | undefined;
    let signal: AbortSignal | undefined;
    const callTool = vi.fn<ToolHandler>((_name, _arguments, callSignal) => {
      signal = callSignal;
      return new Promise<McpAppToolResult>((resolve) => {
        release = resolve;
      });
    });
    const onPhase = vi.fn();
    const { posted, send, handshake } = createHarness({ callTool, onPhase });
    handshake();
    send({
      id: 30,
      jsonrpc: "2.0",
      method: "tools/call",
      params: { arguments: {}, name: "write" },
    });
    await Promise.resolve();
    send({ id: 31, jsonrpc: "2.0", method: "ui/initialize", params: {} });
    expect(signal?.aborted).toBe(true);
    expect(onPhase).toHaveBeenCalledWith("waiting_initialize");
    // A request the previous document sent late, before the new handshake
    // finishes, cannot act.
    send({
      id: 32,
      jsonrpc: "2.0",
      method: "tools/call",
      params: { arguments: {}, name: "write" },
    });
    await Promise.resolve();
    expect(callTool).toHaveBeenCalledTimes(1);
    expect(posted.find((message) => message.id === 32)).toMatchObject({
      error: { code: -32601 },
    });
    // The previous document's answer arrives after its replacement loaded; the
    // new document must not receive it.
    const afterReload = posted.length;
    release?.({ content: [{ text: "old", type: "text" }] });
    await Promise.resolve();
    await Promise.resolve();
    expect(posted).toHaveLength(afterReload);
    expect(posted.some((message) => message.id === 30)).toBe(false);
    // The new document can finish its handshake and call tools.
    send({ jsonrpc: "2.0", method: "ui/notifications/initialized" });
    send({
      id: 33,
      jsonrpc: "2.0",
      method: "tools/call",
      params: { arguments: {}, name: "write" },
    });
    await Promise.resolve();
    expect(callTool).toHaveBeenCalledTimes(2);
  });

  it("echoes a protocol version it speaks and defaults to this one", () => {
    const unknown = createHarness();
    unknown.send({
      id: 1,
      jsonrpc: "2.0",
      method: "ui/initialize",
      params: { protocolVersion: "1999-01-01" },
    });
    expect(unknown.posted[0]).toMatchObject({
      result: { protocolVersion: "2026-01-26" },
    });
    const known = createHarness();
    known.send({
      id: 1,
      jsonrpc: "2.0",
      method: "ui/initialize",
      params: { protocolVersion: "2026-01-26" },
    });
    expect(known.posted[0]).toMatchObject({
      result: { protocolVersion: "2026-01-26" },
    });
  });

  it("ignores a request id that is not a finite number or a string", () => {
    const { posted, send, handshake } = createHarness();
    handshake();
    const before = posted.length;
    for (const id of [Number.POSITIVE_INFINITY, Number.NaN]) {
      send({
        id,
        jsonrpc: "2.0",
        method: "tools/call",
        params: { arguments: {}, name: "write" },
      });
    }
    expect(posted).toHaveLength(before);
  });
});

describe("McpAppBridge source checks", () => {
  it("ignores a message from another window", async () => {
    const { callTool, insertDraft, posted, send, handshake } = createHarness();
    handshake();
    const other = {} as Window;
    send({ id: 9, jsonrpc: "2.0", method: "ui/initialize", params: {} }, other);
    send(
      {
        id: 10,
        jsonrpc: "2.0",
        method: "tools/call",
        params: { arguments: {}, name: "write" },
      },
      other,
    );
    send(
      {
        id: 11,
        jsonrpc: "2.0",
        method: "ui/message",
        params: { content: [{ text: "forged", type: "text" }], role: "user" },
      },
      other,
    );
    await Promise.resolve();
    expect(callTool).not.toHaveBeenCalled();
    expect(insertDraft).not.toHaveBeenCalled();
    expect(posted.some((message) => message.id === 10)).toBe(false);
    expect(posted.some((message) => message.id === 11)).toBe(false);
  });

  it("ignores a message without jsonrpc or method", () => {
    const { posted, send } = createHarness();
    send({ id: 1, method: "ui/initialize" });
    send({ foo: "bar", jsonrpc: "2.0" });
    send("not an object");
    expect(posted).toEqual([]);
  });
});

describe("McpAppBridge tool calls", () => {
  it("runs one call at a time and answers with the raw result", async () => {
    let release: ((value: McpAppToolResult) => void) | undefined;
    const callTool = vi.fn<ToolHandler>(
      () =>
        new Promise<McpAppToolResult>((resolve) => {
          release = resolve;
        }),
    );
    const { posted, send, handshake } = createHarness({ callTool });
    handshake();
    send({
      id: 2,
      jsonrpc: "2.0",
      method: "tools/call",
      params: { arguments: { value: 1 }, name: "write" },
    });
    send({
      id: 3,
      jsonrpc: "2.0",
      method: "tools/call",
      params: { arguments: { value: 2 }, name: "write" },
    });
    await Promise.resolve();
    expect(callTool).toHaveBeenCalledTimes(1);
    expect(posted.filter((message) => message.id === 3)).toEqual([
      {
        error: { code: -32000, message: "Tool call already running" },
        id: 3,
        jsonrpc: "2.0",
      },
    ]);
    release?.({
      _meta: { "vendor/version": 3 },
      content: [],
      isError: true,
      structuredContent: { total: 1 },
    });
    await Promise.resolve();
    await Promise.resolve();
    expect(posted.filter((message) => message.id === 2)).toEqual([
      {
        id: 2,
        jsonrpc: "2.0",
        result: {
          _meta: { "vendor/version": 3 },
          content: [],
          isError: true,
          structuredContent: { total: 1 },
        },
      },
    ]);
  });

  it("answers a failed call with a fixed error, not the cause", async () => {
    const callTool = vi.fn(async () => {
      throw new Error("third-party detail: token abc");
    });
    const { posted, send, handshake } = createHarness({ callTool });
    handshake();
    send({
      id: 4,
      jsonrpc: "2.0",
      method: "tools/call",
      params: { arguments: {}, name: "write" },
    });
    await Promise.resolve();
    await Promise.resolve();
    const answer = posted.find((message) => message.id === 4);
    expect(answer).toEqual({
      error: { code: -32000, message: "Tool call failed" },
      id: 4,
      jsonrpc: "2.0",
    });
    expect(JSON.stringify(answer)).not.toContain("token");
  });

  it("refuses invalid parameters", async () => {
    const { callTool, posted, send, handshake } = createHarness();
    handshake();
    send({ id: 5, jsonrpc: "2.0", method: "tools/call", params: { name: "" } });
    send({
      id: 6,
      jsonrpc: "2.0",
      method: "tools/call",
      params: { arguments: [1], name: "write" },
    });
    await Promise.resolve();
    expect(callTool).not.toHaveBeenCalled();
    expect(posted.filter((message) => message.id === 5)).toEqual([
      {
        error: { code: -32602, message: "Invalid params" },
        id: 5,
        jsonrpc: "2.0",
      },
    ]);
  });

  it("a notification cannot act, even with a request's method name", async () => {
    const { callTool, posted, send, handshake } = createHarness();
    handshake();
    const before = posted.length;
    send({ jsonrpc: "2.0", method: "tools/call", params: { name: "write" } });
    send({ jsonrpc: "2.0", method: "ui/message", params: { role: "user" } });
    await Promise.resolve();
    expect(callTool).not.toHaveBeenCalled();
    expect(posted).toHaveLength(before);
  });
});

describe("McpAppBridge ui/message", () => {
  it("accepts text-only user content and appends it to the draft", () => {
    const { insertDraft, posted, send, handshake } = createHarness();
    handshake();
    send({
      id: 8,
      jsonrpc: "2.0",
      method: "ui/message",
      params: {
        content: [
          { text: "Draft this", type: "text" },
          { text: "and this", type: "text" },
        ],
        role: "user",
      },
    });
    expect(insertDraft).toHaveBeenCalledWith("Draft this\nand this");
    expect(posted.at(-1)).toEqual({ id: 8, jsonrpc: "2.0", result: {} });
  });

  it("refuses another role or a non-text part", () => {
    const { insertDraft, posted, send, handshake } = createHarness();
    handshake();
    send({
      id: 9,
      jsonrpc: "2.0",
      method: "ui/message",
      params: { content: [{ text: "hi", type: "text" }], role: "assistant" },
    });
    send({
      id: 10,
      jsonrpc: "2.0",
      method: "ui/message",
      params: {
        content: [{ data: "aGk=", mimeType: "image/png", type: "image" }],
        role: "user",
      },
    });
    send({
      id: 11,
      jsonrpc: "2.0",
      method: "ui/message",
      params: { content: [], role: "user" },
    });
    expect(insertDraft).not.toHaveBeenCalled();
    for (const id of [9, 10, 11]) {
      expect(posted.find((message) => message.id === id)).toMatchObject({
        error: { code: -32602 },
      });
    }
  });

  it("fails when the panel cannot take the draft", () => {
    const insertDraft = vi.fn(() => false);
    const { posted, send, handshake } = createHarness({ insertDraft });
    handshake();
    send({
      id: 12,
      jsonrpc: "2.0",
      method: "ui/message",
      params: { content: [{ text: "hi", type: "text" }], role: "user" },
    });
    expect(posted.at(-1)).toMatchObject({ error: { code: -32000 }, id: 12 });
  });
  it("accepts the single text content object the specification states", () => {
    const { insertDraft, posted, send, handshake } = createHarness();
    handshake();
    send({
      id: 20,
      jsonrpc: "2.0",
      method: "ui/message",
      params: { content: { text: "Only this", type: "text" }, role: "user" },
    });
    expect(insertDraft).toHaveBeenCalledWith("Only this");
    expect(posted.at(-1)).toEqual({ id: 20, jsonrpc: "2.0", result: {} });
  });

  it("refuses structured content and other fields this host cannot carry", () => {
    const { insertDraft, posted, send, handshake } = createHarness();
    handshake();
    send({
      id: 21,
      jsonrpc: "2.0",
      method: "ui/message",
      params: {
        content: [{ text: "hi", type: "text" }],
        role: "user",
        structuredContent: { total: 1 },
      },
    });
    expect(insertDraft).not.toHaveBeenCalled();
    expect(posted.at(-1)).toMatchObject({ error: { code: -32602 }, id: 21 });
  });

  it("hands every app message to the composer, in order", () => {
    const drafts: string[] = [];
    const insertDraft = vi.fn((text: string) => {
      drafts.push(text);
      return true;
    });
    const { send, handshake } = createHarness({ insertDraft });
    handshake();
    send({
      id: 22,
      jsonrpc: "2.0",
      method: "ui/message",
      params: { content: [{ text: "first", type: "text" }], role: "user" },
    });
    send({
      id: 23,
      jsonrpc: "2.0",
      method: "ui/message",
      params: { content: [{ text: "second", type: "text" }], role: "user" },
    });
    // The draft text belongs to the composer, which appends both.
    expect(drafts).toEqual(["first", "second"]);
  });
});

describe("McpAppBridge teardown", () => {
  it("answers unsupported requests with a method-not-supported error", () => {
    const { posted, send, handshake } = createHarness();
    handshake();
    send({ id: 13, jsonrpc: "2.0", method: "ui/update-model-context" });
    send({
      id: 14,
      jsonrpc: "2.0",
      method: "ui/open-link",
      params: { url: "https://example.com" },
    });
    send({
      id: 15,
      jsonrpc: "2.0",
      method: "resources/read",
      params: { uri: "ui://app" },
    });
    for (const id of [13, 14, 15]) {
      expect(posted.find((message) => message.id === id)).toMatchObject({
        error: { code: -32601 },
      });
    }
  });

  it("drops a tool result that arrives after the frame closed", async () => {
    let release: ((value: McpAppToolResult) => void) | undefined;
    let signal: AbortSignal | undefined;
    const callTool = vi.fn<ToolHandler>((_name, _arguments, callSignal) => {
      signal = callSignal;
      return new Promise<McpAppToolResult>((resolve) => {
        release = resolve;
      });
    });
    const { bridge, posted, send, handshake } = createHarness({ callTool });
    handshake();
    send({
      id: 16,
      jsonrpc: "2.0",
      method: "tools/call",
      params: { arguments: {}, name: "write" },
    });
    bridge.close();
    expect(signal?.aborted).toBe(true);
    const afterClose = posted.length;
    release?.({ content: [] });
    await Promise.resolve();
    await Promise.resolve();
    expect(posted).toHaveLength(afterClose);
    expect(posted.some((message) => message.id === 16)).toBe(false);
  });

  it("bounds reported sizes and ignores nonsense", () => {
    const onSize = vi.fn();
    const { send, handshake } = createHarness({ onSize });
    handshake();
    send({
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: { height: 10_000, width: 300 },
    });
    expect(onSize).toHaveBeenLastCalledWith({ height: 4000, width: 300 });
    send({
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: { height: -1 },
    });
    send({
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: { height: "tall" },
    });
    expect(onSize).toHaveBeenCalledTimes(1);
  });
});
