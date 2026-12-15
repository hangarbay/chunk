(function () {
  "use strict";

  var pages = [
    { t: "Overview", u: "/docs/", d: "Getting started" },
    { t: "Install", u: "/docs/install/", d: "Getting started" },
    { t: "Reviewing a diff", u: "/docs/guides/review/", d: "Guides" },
    { t: "Working with agents", u: "/docs/guides/agents/", d: "Guides" },
    { t: "CLI reference", u: "/docs/reference/cli/", d: "Reference" },
    { t: "Architecture", u: "/docs/reference/architecture/", d: "Reference" },
    { t: "Troubleshooting", u: "/docs/troubleshooting/", d: "Reference" },
    { t: "Contributing", u: "/docs/contributing/", d: "Project" },

    { t: "Install with Homebrew", u: "/docs/install/#homebrew", d: "Install" },
    { t: "Install with DNF / yum", u: "/docs/install/#dnf", d: "Install" },
    { t: "Install with Go", u: "/docs/install/#go", d: "Install" },
    { t: "Build from source", u: "/docs/install/#source", d: "Install" },
    { t: "Open a review", u: "/docs/guides/review/#open", d: "Reviewing a diff" },
    { t: "Select and comment", u: "/docs/guides/review/#comment", d: "Reviewing a diff" },
    { t: "Threads and replies", u: "/docs/guides/review/#threads", d: "Reviewing a diff" },
    { t: "Keys", u: "/docs/guides/review/#keys", d: "Reviewing a diff" },
    { t: "Marks", u: "/docs/guides/review/#marks", d: "Reviewing a diff" },
    { t: "Connect an agent", u: "/docs/guides/agents/#connect", d: "Working with agents" },
    { t: "Pairing", u: "/docs/guides/agents/#pairing", d: "Working with agents" },
    { t: "Comment wakes", u: "/docs/guides/agents/#wakes", d: "Working with agents" },
    { t: "Disconnect a bridge", u: "/docs/guides/agents/#disconnect", d: "Working with agents" },
    { t: "Session commands", u: "/docs/reference/cli/#session", d: "CLI reference" },
    { t: "chunk mcp flags", u: "/docs/reference/cli/#mcp", d: "CLI reference" },
    { t: "Store and sockets", u: "/docs/reference/architecture/#store", d: "Architecture" },
    { t: "Writer slot and epochs", u: "/docs/reference/architecture/#writer", d: "Architecture" },
    { t: "No pairing", u: "/docs/troubleshooting/#pairing", d: "Troubleshooting" },
    { t: "Logs", u: "/docs/troubleshooting/#logs", d: "Troubleshooting" },
    { t: "Reset local state", u: "/docs/troubleshooting/#reset", d: "Troubleshooting" }
  ];

  document.querySelectorAll(".code").forEach(function (block) {
    var btn = block.querySelector(".copy");
    if (!btn) return;
    btn.addEventListener("click", function () {
      var pre = block.querySelector("pre");
      navigator.clipboard.writeText(pre.innerText).then(function () {
        btn.textContent = "copied";
        setTimeout(function () { btn.textContent = "copy"; }, 1200);
      });
    });
  });

  var menu = document.querySelector(".menu-btn");
  if (menu) {
    menu.addEventListener("click", function () {
      var open = document.body.classList.toggle("nav-open");
      menu.setAttribute("aria-expanded", open ? "true" : "false");
    });
  }

  var input = document.querySelector(".search input");
  var panel = document.querySelector(".results");
  if (!input || !panel) return;

  var sel = -1;

  function close() {
    panel.classList.remove("open");
    sel = -1;
  }

  function render(list) {
    panel.innerHTML = "";
    if (!list.length) {
      var empty = document.createElement("div");
      empty.className = "empty";
      empty.textContent = "no matches";
      panel.appendChild(empty);
    }
    list.slice(0, 8).forEach(function (page, i) {
      var a = document.createElement("a");
      a.href = page.u;
      a.innerHTML = page.t + "<span>" + page.d + "</span>";
      if (i === sel) a.className = "sel";
      a.addEventListener("click", close);
      panel.appendChild(a);
    });
    panel.classList.add("open");
  }

  input.addEventListener("input", function () {
    var q = input.value.trim().toLowerCase();
    sel = -1;
    if (!q) { close(); return; }
    render(pages.filter(function (page) {
      return (page.t + " " + page.d + " " + page.u).toLowerCase().indexOf(q) !== -1;
    }));
  });

  input.addEventListener("keydown", function (event) {
    var links = panel.querySelectorAll("a");
    if (event.key === "ArrowDown" && links.length) {
      event.preventDefault();
      sel = Math.min(sel + 1, links.length - 1);
      links.forEach(function (el, i) { el.classList.toggle("sel", i === sel); });
    } else if (event.key === "ArrowUp" && links.length) {
      event.preventDefault();
      sel = Math.max(sel - 1, 0);
      links.forEach(function (el, i) { el.classList.toggle("sel", i === sel); });
    } else if (event.key === "Enter") {
      var target = links[sel >= 0 ? sel : 0];
      if (target) { window.location.href = target.href; }
    } else if (event.key === "Escape") {
      input.value = "";
      close();
      input.blur();
    }
  });

  document.addEventListener("click", function (event) {
    if (!event.target.closest(".search")) close();
  });

  document.addEventListener("keydown", function (event) {
    if (event.key === "/" && document.activeElement !== input &&
        !/^(INPUT|TEXTAREA)$/.test(document.activeElement.tagName)) {
      event.preventDefault();
      input.focus();
    }
  });
})();
