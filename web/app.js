(function () {
  const badge = document.getElementById("wasmStatus");
  const term = document.getElementById("terminalOut");
  const nickBadge = document.getElementById("nickBadge");
  const chanBody = document.getElementById("chanBody");
  const nickEl = document.getElementById("nickInput");
  const viewEl = document.getElementById("viewMode");
  const scriptEl = document.getElementById("cmdScript");

  const presets = {
    chat: {
      nick: "jinto",
      cmds: "/join #systems\nHello from Go 1.27 net-irc-client!\n/topic @jmjlabs Polyglot Systems Architecture"
    },
    collision: {
      nick: "taken",
      cmds: "/join #go\nAutomatic 433 nickname collision recovery succeeded!"
    },
    ctcp: {
      nick: "architect",
      cmds: "/join #systems\n/me runs go test -race -v ./...\n/whois sysbot"
    },
    whisper: {
      nick: "jinto",
      cmds: "/join #ops\n/msg sysbot health check ping"
    }
  };

  let lastResult = null;

  document.querySelectorAll("[data-preset]").forEach((btn) => {
    btn.addEventListener("click", () => {
      const p = presets[btn.dataset.preset];
      if (!p) return;
      nickEl.value = p.nick;
      scriptEl.value = p.cmds;
      runSession();
    });
  });

  viewEl.addEventListener("change", renderOutput);

  function renderOutput() {
    if (!lastResult) return;
    const mode = viewEl.value;
    if (mode === "events") {
      term.textContent = lastResult.events_log;
    } else if (mode === "wire") {
      term.textContent = lastResult.wire_trace;
    } else {
      term.textContent =
        "--- Client Event View ---\n" + lastResult.events_log +
        "\n\n--- Raw RFC 2812 Wire Frames ---\n" + lastResult.wire_trace;
    }
  }

  function runSession() {
    if (typeof window.jmjDemoDispatch !== "function") return;
    const res = JSON.parse(window.jmjDemoDispatch(JSON.stringify({
      nick: nickEl.value,
      commands: scriptEl.value
    })));
    lastResult = res;
    nickBadge.textContent = "Nick: " + res.current_nick + " | PONGs: " + res.pongs_sent;
    renderOutput();

    chanBody.innerHTML = "";
    (res.channels || []).forEach((ch) => {
      const tr = document.createElement("tr");
      tr.innerHTML =
        "<td>" + ch.name + "</td>" +
        "<td>" + (ch.topic || "—") + "</td>" +
        "<td>" + (ch.members || []).join(", ") + "</td>";
      chanBody.appendChild(tr);
    });
  }

  document.getElementById("runBtn").addEventListener("click", runSession);

  async function bootWasm() {
    try {
      const go = new Go();
      const result = await WebAssembly.instantiateStreaming(fetch("./demo.wasm"), go.importObject);
      go.run(result.instance);
      badge.textContent = "Go 1.27 WASM Active";
      badge.classList.add("ready");
      runSession();
    } catch (err) {
      badge.textContent = "WASM Load Failed";
      term.textContent = "Unable to load demo.wasm: " + err.message;
    }
  }

  bootWasm();
})();
