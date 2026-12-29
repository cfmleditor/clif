"use strict";

// Editor tabs. Without JavaScript every panel stays visible.
document.querySelectorAll("[data-tabs]").forEach(function (box, group) {
  const panels = Array.from(box.querySelectorAll(".panel"));
  const list = document.createElement("div");
  list.className = "tablist";
  list.setAttribute("role", "tablist");
  list.setAttribute("aria-label", "Editor");

  const tabs = panels.map(function (panel, i) {
    const tab = document.createElement("button");
    const prefix = group === 0 ? "" : group + "-";
    tab.type = "button";
    tab.id = "tab-" + prefix + i;
    tab.textContent = panel.dataset.label;
    tab.setAttribute("role", "tab");
    tab.setAttribute("aria-controls", "panel-" + prefix + i);
    panel.id = "panel-" + prefix + i;
    panel.setAttribute("role", "tabpanel");
    panel.setAttribute("aria-labelledby", tab.id);
    list.appendChild(tab);
    return tab;
  });

  function select(n) {
    tabs.forEach(function (tab, i) {
      tab.setAttribute("aria-selected", String(i === n));
      tab.tabIndex = i === n ? 0 : -1;
      panels[i].hidden = i !== n;
    });
  }

  tabs.forEach(function (tab, i) {
    tab.addEventListener("click", function () { select(i); });
    tab.addEventListener("keydown", function (event) {
      const last = tabs.length - 1;
      const next = {
        ArrowRight: i === last ? 0 : i + 1,
        ArrowLeft: i === 0 ? last : i - 1,
        Home: 0,
        End: last,
      }[event.key];
      if (next === undefined) return;
      event.preventDefault();
      select(next);
      tabs[next].focus();
    });
  });

  box.prepend(list);
  select(0);
});

// Expression of interest. With data-endpoint set the form posts there; without
// it, the request becomes a public GitHub issue, so no personal fields are
// asked for.
(function () {
  const form = document.getElementById("interest-form");
  if (!form) return;
  const endpoint = form.dataset.endpoint.trim();
  const status = document.getElementById("form-status");
  const button = form.querySelector("button[type=submit]");

  if (!endpoint) {
    form.querySelectorAll("[data-private-only]").forEach(function (el) {
      el.hidden = true;
      el.querySelectorAll("input").forEach(function (input) { input.disabled = true; });
      if (el.matches("label")) el.querySelector("input").disabled = true;
    });
    form.querySelector("[data-public-only]").hidden = false;
    button.textContent = "Continue on GitHub";
  }

  function say(text, isError) {
    status.textContent = text;
    status.classList.toggle("error", Boolean(isError));
  }

  form.addEventListener("submit", async function (event) {
    event.preventDefault();
    const data = new FormData(form);
    if (data.get("_gotcha")) return;

    const interests = data.getAll("interest");
    if (!interests.length) {
      say("Choose at least one thing you are interested in.", true);
      form.querySelector("[name=interest]").focus();
      return;
    }
    if (!form.reportValidity()) return;

    if (!endpoint) {
      const body = [
        "**Interested in:** " + interests.join(", "),
        "**CFML developers:** " + (data.get("team") || "not said"),
        "",
        data.get("message") || "",
      ].join("\n");
      const url = "https://github.com/" + form.dataset.repo + "/issues/new?" +
        new URLSearchParams({ title: "Interest: " + interests.join(", "), body: body });
      window.open(url, "_blank", "noopener");
      status.classList.remove("error");
      status.textContent = "Finish by submitting the issue on GitHub. ";
      const link = document.createElement("a");
      link.href = url;
      link.target = "_blank";
      link.rel = "noopener";
      link.textContent = "Open it if no new tab appeared.";
      status.appendChild(link);
      return;
    }

    const payload = Object.fromEntries(data);
    payload.interest = interests.join(", ");
    delete payload._gotcha;

    button.disabled = true;
    say("Sending…");
    try {
      const response = await fetch(endpoint, {
        method: "POST",
        headers: { Accept: "application/json", "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      if (!response.ok) throw new Error("HTTP " + response.status);
      form.reset();
      say("Thank you. We have your details.");
    } catch (error) {
      say("Sorry, that did not send. Please try again in a moment.", true);
    } finally {
      button.disabled = false;
    }
  });
})();
