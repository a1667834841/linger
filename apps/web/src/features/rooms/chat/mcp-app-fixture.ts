/**
 * A self-contained App for host tests and acceptance runs: it performs the
 * handshake, shows what the host sent, and offers the two actions a confirmed
 * tool result can take. It has no dependency and no network access, so it also
 * works under the host's policy. Tests may point it at a stand-in host through
 * `window.__mcpAppFixtureHost`; otherwise it talks to `window.parent`.
 */
export const mcpAppFixtureHtml = `<!doctype html>
<html>
  <head><meta charset="utf-8" /><title>Fixture App</title></head>
  <body>
    <p id="status">Starting</p>
    <p id="result">No result</p>
    <button id="run" type="button">Run tool</button>
    <button id="draft" type="button">Draft a message</button>
    <script>
      (function () {
        var host = window.__mcpAppFixtureHost || window.parent;
        var pending = new Map();
        var nextId = 1;
        function text(id, value) {
          document.getElementById(id).textContent = value;
        }
        function request(method, params) {
          var id = nextId++;
          var answer = new Promise(function (resolve) {
            pending.set(id, resolve);
          });
          host.postMessage(
            { id: id, jsonrpc: "2.0", method: method, params: params },
            "*",
          );
          return answer;
        }
        window.addEventListener("message", function (event) {
          var data = event.data;
          if (!data || data.jsonrpc !== "2.0") return;
          if (data.id !== undefined && pending.has(data.id)) {
            var resolve = pending.get(data.id);
            pending.delete(data.id);
            resolve(data);
            return;
          }
          if (data.method === "ui/notifications/tool-input") {
            text("status", "Input: " + JSON.stringify(data.params.arguments));
          }
          if (data.method === "ui/notifications/tool-result") {
            text("result", "Result: " + data.params.content[0].text);
          }
        });
        document.getElementById("run").addEventListener("click", function () {
          request("tools/call", { arguments: { value: 2 }, name: "echo" }).then(
            function (answer) {
              text(
                "status",
                answer.error
                  ? "Call failed"
                  : "Called: " + answer.result.content[0].text,
              );
            },
          );
        });
        document.getElementById("draft").addEventListener("click", function () {
          request("ui/message", {
            content: [{ text: "Fixture draft", type: "text" }],
            role: "user",
          }).then(function (answer) {
            text("status", answer.error ? "Draft refused" : "Draft ready");
          });
        });
        request("ui/initialize", {
          appInfo: { name: "Fixture" },
          protocolVersion: "2026-01-26",
        }).then(function (answer) {
          text("status", "Ready: " + answer.result.protocolVersion);
          host.postMessage(
            { jsonrpc: "2.0", method: "ui/notifications/initialized" },
            "*",
          );
        });
      })();
    </script>
  </body>
</html>
`;
