/* whatsapp-cli · terminal demo
 * Scripted replay — not a live WhatsApp connection. See the caption under the
 * terminal for what each tab actually represents.
 */

(() => {
  "use strict";

  const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  /* ---------- Transcript data ---------- */
  /* whatsapp-cli's own documented `sync` progress output (README § Command: sync). */
  const SYNC_LINES = [
    "$ whatsapp-cli sync",
    "\u{1F680} Starting WhatsApp sync...",
    "✓ Connected to WhatsApp",
    "\u{1F504} Listening for messages... (Press Ctrl+C to stop)",
    "\u{1F4DC} Processing history sync (42 conversations)...",
    "\u{1F4AC} Synced 1234 messages...",
    "^C",
    "✓ Sync completed. Total messages synced: 1234",
  ];

  /* Illustrative companion script over the local `messages` table — sample
   * data, not a real chat backup, and not a whatsapp-cli subcommand. */
  const AGENT_LINES = [
    "$ python3 chat_backup_agent.py",
    "» which group chat grew the most this year?",
    "  SELECT chat_jid, COUNT(*) FROM messages",
    "  WHERE strftime('%Y', timestamp) = '2026'",
    "  GROUP BY chat_jid ORDER BY 2 DESC LIMIT 1;",
    "  Book Club — 1,842 messages (+340% vs. 2025)",
    "",
    "» when did I last hear from Mom?",
    "  SELECT MAX(timestamp) FROM messages",
    "  WHERE chat_jid = ? AND is_from_me = 0;",
    '  3 days ago, 21:14 — "sounds good, see you sunday"',
    "",
    "» any media I haven't backed up locally?",
    "  SELECT COUNT(*) FROM messages",
    "  WHERE media_type != '' AND local_path IS NULL;",
    "  212 messages reference media not yet downloaded.",
    "  Fetch each with whatsapp-cli media download --message-id ID.",
  ];

  const TRANSCRIPTS = { sync: SYNC_LINES, agent: AGENT_LINES };
  const typed = { sync: false, agent: false };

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
