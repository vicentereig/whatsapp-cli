/* whatsapp-cli · terminal demo
 * Scripted replay — not a live WhatsApp connection. See the caption under the
 * terminal for what each tab actually represents.
 */

(() => {
  "use strict";

  const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  /* ---------- Transcript data ---------- */
  // Selected progress lines from App.Sync on stderr.
  const SYNC_LINES = [
    "$ whatsapp sync",
    "ℹ️  whatsapp version: v1.4.0",
    "\u{1F680} Starting WhatsApp sync...",
    "✓ Connected to WhatsApp",
    "\u{1F504} Listening for messages... (Press Ctrl+C to stop)",
    "\u{1F4DC} Processing history sync (42 conversations)...",
    "\u{1F4AC} Synced 1234 messages...",
    "^C",
    "✓ Sync completed. Total messages synced: 1234",
  ];

  // Shell comments summarize fictional results without imitating JSON output.
  const DISCOVERY_LINES = [
    '$ whatsapp messages search --query "East Gate"',
    "# Sunday ride at East Gate",
    "",
    "$ whatsapp events list",
    "# Sunday ride · East Gate",
    "# Starts 2027-01-10 09:00 +01:00",
    "# Canceled: false",
    "# RSVPs unavailable (total: null)",
    "",
    "$ whatsapp polls list",
    "# Which route should we take?",
    "# 8 observed voters",
    "# River path (6 votes)",
    "# Hill loop (3 votes)",
  ];

  const TRANSCRIPTS = { sync: SYNC_LINES, discovery: DISCOVERY_LINES };
  const typed = { sync: false, discovery: false };

  /* ---------- Typewriter ---------- */

  function typeInto(codeEl, lines) {
    if (reducedMotion) {
      codeEl.textContent = lines.join("\n");
      return;
    }

    const caret = document.createElement("span");
    caret.className = "terminal__caret";
    caret.setAttribute("aria-hidden", "true");

    let line = 0;
    let char = 0;

    function step() {
      if (line >= lines.length) return;
      const current = lines[line];
      if (char <= current.length) {
        const soFar = lines.slice(0, line).concat(current.slice(0, char)).join("\n");
        codeEl.textContent = soFar;
        codeEl.appendChild(caret);
        char++;
        setTimeout(step, current.length === 0 ? 40 : 14);
      } else {
        line++;
        char = 0;
        setTimeout(step, 90);
      }
    }
    step();
  }

  function ensureTyped(name) {
    if (typed[name]) return;
    typed[name] = true;
    const panel = document.querySelector(`[data-panel="${name}"]`);
    const codeEl = panel.querySelector("code");
    typeInto(codeEl, TRANSCRIPTS[name]);
  }

  /* ---------- Tabs ---------- */

  const tabs = Array.from(document.querySelectorAll("[data-tab]"));
  const panels = Array.from(document.querySelectorAll("[data-panel]"));

  function activate(name) {
    tabs.forEach((tab) => {
      const isActive = tab.dataset.tab === name;
      tab.setAttribute("aria-selected", String(isActive));
      tab.tabIndex = isActive ? 0 : -1;
    });
    panels.forEach((panel) => {
      const isActive = panel.dataset.panel === name;
      panel.hidden = !isActive;
    });
    ensureTyped(name);
  }

  tabs.forEach((tab, i) => {
    tab.addEventListener("click", () => activate(tab.dataset.tab));
    tab.addEventListener("keydown", (e) => {
      if (e.key !== "ArrowRight" && e.key !== "ArrowLeft") return;
      e.preventDefault();
      const next = e.key === "ArrowRight"
        ? tabs[(i + 1) % tabs.length]
        : tabs[(i - 1 + tabs.length) % tabs.length];
      next.focus();
      activate(next.dataset.tab);
    });
  });

  /* Start the first tab's transcript once the terminal scrolls into view. */
  const terminal = document.querySelector("[data-terminal]");
  if (terminal) {
    const io = new IntersectionObserver((entries) => {
      entries.forEach((entry) => {
        if (entry.isIntersecting) {
          ensureTyped("sync");
          io.disconnect();
        }
      });
    }, { threshold: 0.3 });
    io.observe(terminal);
  }

  /* ---------- Copy to clipboard ---------- */

  const status = document.getElementById("copy-status");
  document.querySelectorAll(".copy-btn").forEach((btn) => {
    const target = document.getElementById(btn.dataset.copyTarget);
    let reset;
    btn.addEventListener("click", async () => {
      clearTimeout(reset);
      try {
        await navigator.clipboard.writeText(target.textContent);
        btn.textContent = "Copied";
        status.textContent = "Copied " + target.textContent;
      } catch {
        window.getSelection().selectAllChildren(target);
        btn.textContent = "Selected";
        status.textContent = "Command selected. Use your device’s copy shortcut.";
      }
      reset = setTimeout(() => {
        btn.textContent = "Copy";
        status.textContent = "";
      }, 2500);
    });
  });
})();
