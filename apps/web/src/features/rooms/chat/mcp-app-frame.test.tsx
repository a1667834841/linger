// @vitest-environment jsdom

import { act, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { McpAppFrame } from "./mcp-app-frame";

const appHtml =
  "<html><head><title>App</title></head><body><button>Go</button></body></html>";

function frameWindow(frame: HTMLIFrameElement) {
  const child = frame.contentWindow;
  if (!child) throw new Error("the frame has no window");
  return child;
}

/** Collects what the host posts back into the App document. */
function watchFrame(frame: HTMLIFrameElement) {
  const posted: Array<Record<string, unknown>> = [];
  frameWindow(frame).addEventListener("message", (event) => {
    posted.push(event.data as Record<string, unknown>);
  });
  return posted;
}

async function postToFrame(frame: HTMLIFrameElement, data: unknown) {
  const child = frameWindow(frame);
  await act(async () => {
    // The browser stamps `event.source` with the frame window that posted. jsdom
    // cannot post from a child window to its parent, so dispatch the event the
    // browser would deliver.
    window.dispatchEvent(
      new MessageEvent("message", {
        data,
        source: child,
      }),
    );
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
}

function initialize(id: number) {
  return {
    id,
    jsonrpc: "2.0",
    method: "ui/initialize",
    params: { appCapabilities: {}, protocolVersion: "2026-01-26" },
  };
}

const initialized = { jsonrpc: "2.0", method: "ui/notifications/initialized" };

function callToolRequest(id: number, name: string) {
  return {
    id,
    jsonrpc: "2.0",
    method: "tools/call",
    params: { arguments: { value: id }, name },
  };
}

function renderFrame(
  overrides: Partial<Parameters<typeof McpAppFrame>[0]> = {},
) {
  const props = {
    callTool: vi.fn(async () => ({ content: [] })),
    html: appHtml,
    insertDraft: vi.fn(() => true),
    interactive: true,
    title: "Interactive result",
    toolInput: {},
    toolResult: { content: [] },
    ...overrides,
  };
  const view = render(<McpAppFrame {...props} />);
  const frame = () =>
    screen.getByTitle<HTMLIFrameElement>("Interactive result");
  return { frame, props, view };
}

describe("McpAppFrame", () => {
  it("hides the App in a script-only sandbox with the host policy", () => {
    const { frame } = renderFrame();
    const iframe = frame();
    expect(iframe.getAttribute("sandbox")).toBe("allow-scripts");
    expect(iframe.getAttribute("sandbox")).not.toContain("allow-same-origin");
    const source = iframe.getAttribute("srcdoc") ?? "";
    expect(source.startsWith("<!doctype html>")).toBe(true);
    expect(source).toContain('http-equiv="Content-Security-Policy"');
    expect(source).toContain("connect-src 'none'");
  });

  it("replaces the frame when the App document changes", () => {
    const { frame, props, view } = renderFrame();
    const first = frame();
    view.rerender(
      <McpAppFrame
        {...props}
        html={"<html><body><button>Second</button></body></html>"}
      />,
    );
    expect(frame()).not.toBe(first);
  });

  it("replaces the frame when the viewer's authority changes", () => {
    const { frame, props, view } = renderFrame();
    const first = frame();
    view.rerender(<McpAppFrame {...props} interactive={false} />);
    expect(frame()).not.toBe(first);
  });

  it("keeps the same frame while its App and authority stay the same", () => {
    const { frame, props, view } = renderFrame({ interactive: false });
    const first = frame();
    view.rerender(<McpAppFrame {...props} interactive={false} />);
    expect(frame()).toBe(first);
  });

  it("answers the frame's own handshake before the frame loads", async () => {
    const callTool = vi.fn(async () => ({ content: [] }));
    const { frame } = renderFrame({ callTool });
    const iframe = frame();
    const posted = watchFrame(iframe);

    await postToFrame(iframe, initialize(1));
    expect(posted.find((message) => message.id === 1)).toMatchObject({
      result: { protocolVersion: "2026-01-26" },
    });
    await postToFrame(iframe, initialized);
    expect(
      posted
        .filter((message) => typeof message.method === "string")
        .map((message) => message.method),
    ).toEqual(["ui/notifications/tool-input", "ui/notifications/tool-result"]);
    await postToFrame(iframe, callToolRequest(2, "echo"));
    await vi.waitFor(() => {
      expect(posted.find((message) => message.id === 2)).toMatchObject({
        result: { content: [] },
      });
    });
    expect(callTool).toHaveBeenCalledWith(
      "echo",
      { value: 2 },
      expect.any(AbortSignal),
    );
  });

  it("keeps the frame and starts a new session when its document reloads", async () => {
    const callTool = vi.fn(async () => ({ content: [] }));
    const { frame } = renderFrame({ callTool });
    const iframe = frame();
    const child = frameWindow(iframe);
    const posted = watchFrame(iframe);
    await postToFrame(iframe, initialize(1));
    await postToFrame(iframe, initialized);

    // A reload keeps the frame element and its WindowProxy; the new document's
    // script handshakes again.
    await postToFrame(iframe, initialize(2));
    expect(frame()).toBe(iframe);
    expect(frameWindow(frame())).toBe(child);
    expect(posted.find((message) => message.id === 2)).toMatchObject({
      result: { protocolVersion: "2026-01-26" },
    });
    expect(posted.some((message) => message.error)).toBe(false);

    await postToFrame(iframe, initialized);
    await postToFrame(iframe, callToolRequest(3, "echo"));
    await vi.waitFor(() => {
      expect(callTool).toHaveBeenCalledTimes(1);
      expect(posted.find((message) => message.id === 3)).toMatchObject({
        result: { content: [] },
      });
    });
  });

  it("aborts a call in flight and ignores its late answer on reload", async () => {
    let release:
      | ((value: { content: Array<Record<string, unknown>> }) => void)
      | undefined;
    let signal: AbortSignal | undefined;
    const callTool = vi.fn(
      (
        _name: string,
        _arguments: Record<string, unknown>,
        callSignal: AbortSignal,
      ) => {
        signal = callSignal;
        return new Promise<{ content: Array<Record<string, unknown>> }>(
          (resolve) => {
            release = resolve;
          },
        );
      },
    );
    const { frame } = renderFrame({ callTool });
    const iframe = frame();
    const posted = watchFrame(iframe);
    await postToFrame(iframe, initialize(1));
    await postToFrame(iframe, initialized);
    await postToFrame(iframe, callToolRequest(2, "write"));
    await vi.waitFor(() => expect(callTool).toHaveBeenCalledTimes(1));

    await postToFrame(iframe, initialize(3));
    expect(signal?.aborted).toBe(true);
    // A request the previous document sent before its replacement finished
    // handshaking cannot act.
    await postToFrame(iframe, callToolRequest(4, "write"));
    expect(posted.find((message) => message.id === 4)).toMatchObject({
      error: { code: -32601 },
    });
    expect(callTool).toHaveBeenCalledTimes(1);

    const afterReload = posted.length;
    await act(async () => {
      release?.({ content: [{ text: "late", type: "text" }] });
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
    expect(posted).toHaveLength(afterReload);
    expect(posted.some((message) => message.id === 2)).toBe(false);

    await postToFrame(iframe, initialized);
    await postToFrame(iframe, callToolRequest(5, "write"));
    await vi.waitFor(() => expect(callTool).toHaveBeenCalledTimes(2));
  });

  it("handshakes anew after the App document is replaced", async () => {
    const { frame, props, view } = renderFrame();
    const first = frame();
    await postToFrame(first, initialize(1));
    view.rerender(
      <McpAppFrame
        {...props}
        html={"<html><body><button>Second</button></body></html>"}
      />,
    );
    const second = frame();
    expect(second).not.toBe(first);
    const posted = watchFrame(second);
    await postToFrame(second, initialize(2));
    expect(posted.find((message) => message.id === 2)).toMatchObject({
      result: { protocolVersion: "2026-01-26" },
    });
  });

  it("listens for App messages before the frame finishes loading", () => {
    const addEventListener = vi.spyOn(window, "addEventListener");
    try {
      renderFrame();
      const listeners = addEventListener.mock.calls.filter(
        ([type]) => type === "message",
      );
      expect(listeners.length).toBeGreaterThan(0);
    } finally {
      addEventListener.mockRestore();
    }
  });

  it("recovers from a handshake failure when its App document changes", () => {
    vi.useFakeTimers();
    try {
      const { props, view } = renderFrame();
      act(() => {
        vi.advanceTimersByTime(10_000);
      });
      expect(
        view.container.querySelector("[data-mcp-app-placeholder]")?.textContent,
      ).toBe("This interactive result cannot run here");
      view.rerender(
        <McpAppFrame {...props} html={appHtml.replace("Go", "Again")} />,
      );
      expect(
        screen.getByTitle<HTMLIFrameElement>("Interactive result"),
      ).toBeTruthy();
      expect(
        view.container.querySelector("[data-mcp-app-placeholder]"),
      ).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });
});
