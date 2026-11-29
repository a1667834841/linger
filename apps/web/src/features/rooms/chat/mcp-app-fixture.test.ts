// @vitest-environment jsdom

import { JSDOM } from "jsdom";
import { describe, expect, it, vi } from "vitest";

import {
  hostedMcpAppDocument,
  McpAppBridge,
  type McpAppToolResult,
} from "./mcp-app-bridge";
import { mcpAppFixtureHtml } from "./mcp-app-fixture";

/**
 * Runs the fixture App in its own window, as the frame does, and plays the host
 * side with a real bridge. The fixture is a stand-in for a third-party App, so
 * the whole handshake, both actions, and the host's answers run as written.
 */
function startFixture(
  overrides: {
    callTool?: () => Promise<McpAppToolResult>;
    insertDraft?: (text: string) => boolean;
  } = {},
) {
  const outbound: unknown[] = [];
  const dom = new JSDOM(hostedMcpAppDocument(mcpAppFixtureHtml), {
    beforeParse(window) {
      (window as unknown as Record<string, unknown>).__mcpAppFixtureHost = {
        postMessage: (message: unknown) => outbound.push(message),
      };
    },
    runScripts: "dangerously",
    url: "https://app.invalid/",
  });
  const callTool = vi.fn(
    overrides.callTool ??
      (async () => ({ content: [{ text: "echoed", type: "text" }] })),
  );
  const insertDraft = vi.fn(overrides.insertDraft ?? (() => true));
  const bridge = new McpAppBridge({
    callTool,
    hostContext: () => ({ theme: "light" }),
    insertDraft,
    interactive: true,
    onSize: vi.fn(),
    target: () => dom.window as unknown as Window,
    toolInput: { value: 1 },
    toolResult: { content: [{ text: "first", type: "text" }] },
  });
  const flush = async () => {
    for (let round = 0; round < 20; round += 1) {
      await new Promise((resolve) => setTimeout(resolve, 0));
      while (outbound.length) {
        bridge.accept({
          data: outbound.shift(),
          source: dom.window,
        } as unknown as MessageEvent);
      }
    }
  };
  const text = (id: string) =>
    dom.window.document.getElementById(id)?.textContent ?? "";
  const click = (id: string) => dom.window.document.getElementById(id)?.click();
  return { bridge, callTool, click, dom, flush, insertDraft, text };
}

describe("MCP App fixture against the host bridge", () => {
  it("handshakes, then shows the tool input and result the host sent", async () => {
    const { flush, text } = startFixture();
    await flush();
    expect(text("status")).toBe('Input: {"value":1}');
    expect(text("result")).toBe("Result: first");
  });

  it("runs the App's tool action and writes the answer into its view", async () => {
    const { callTool, click, flush, text } = startFixture();
    await flush();
    click("run");
    await flush();
    expect(callTool).toHaveBeenCalledWith(
      "echo",
      { value: 2 },
      expect.any(AbortSignal),
    );
    expect(text("status")).toBe("Called: echoed");
  });

  it("fills the draft from the App's message action", async () => {
    const { click, flush, insertDraft, text } = startFixture();
    await flush();
    click("draft");
    await flush();
    expect(insertDraft).toHaveBeenCalledWith("Fixture draft");
    expect(text("status")).toBe("Draft ready");
  });

  it("reports a refused draft without changing the view", async () => {
    const { click, flush, text } = startFixture({ insertDraft: () => false });
    await flush();
    click("draft");
    await flush();
    expect(text("status")).toBe("Draft refused");
    expect(text("result")).toBe("Result: first");
  });
});
