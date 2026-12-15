// Keyboard browsing and quick judging on the library grid, and job polling.
(function () {
  const cards = () => Array.from(document.querySelectorAll(".grid .card"));
  function move(d) {
    const list = cards();
    if (!list.length) return;
    let i = list.indexOf(document.activeElement);
    i = i < 0 ? 0 : Math.min(list.length - 1, Math.max(0, i + d));
    list[i].focus();
    list[i].scrollIntoView({ block: "nearest" });
  }
  async function setStatus(card, status) {
    const res = await fetch("/api/call/library_update", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ id: card.dataset.id, status: status }),
    });
    if (!res.ok) {
      const e = await res.json().catch(() => ({}));
      alertless(card, (e.error && e.error.message) || "could not save");
      return;
    }
    card.className = card.className.replace(/status-\S+/, "status-" + status);
    let st = card.querySelector(".st");
    const meta = card.querySelector(".meta");
    if (!st && meta) { meta.append(" · "); st = document.createElement("b"); st.className = "st"; meta.append(st); }
    if (st) st.textContent = status;
  }
  function alertless(card, msg) {
    const p = document.createElement("span");
    p.className = "meta";
    p.style.color = "var(--bad)";
    p.textContent = msg;
    card.append(p);
  }
  document.addEventListener("keydown", (ev) => {
    if (ev.target.closest("input, textarea, select") || ev.metaKey || ev.ctrlKey || ev.altKey) return;
    const card = document.activeElement && document.activeElement.closest(".card");
    switch (ev.key) {
      case "j": move(1); break;
      case "k": move(-1); break;
      case " ": {
        const a = card && card.querySelector("audio");
        if (!a) return;
        ev.preventDefault();
        document.querySelectorAll("audio").forEach((x) => { if (x !== a) x.pause(); });
        a.paused ? a.play() : a.pause();
        break;
      }
      case "y": if (card) setStatus(card, "keep"); break;
      case "x": if (card) setStatus(card, "reject"); break;
      case "Enter": if (card && ev.target === card) location.href = "/item/" + card.dataset.id; break;
    }
  });
  const job = document.querySelector(".job[data-state=running]");
  if (job) {
    const poll = async () => {
      const r = await fetch("/api/jobs/" + job.dataset.job).then((x) => x.json()).catch(() => null);
      if (r && r.state !== "running") {
        if (r.state === "done" && r.result && r.result.items && r.result.items.length) {
          location.href = "/item/" + r.result.items[0].id + "?flash=" + encodeURIComponent(r.result.items.length + " new take(s)");
        } else location.reload();
        return;
      }
      setTimeout(poll, 2000);
    };
    setTimeout(poll, 2000);
  }
})();
