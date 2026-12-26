(() => {
  const root = document.documentElement;
  const saved = localStorage.getItem("oblivion-docs-theme");
  if (saved === "light" || saved === "dark") {
    root.setAttribute("data-theme", saved);
  }

  document.addEventListener("DOMContentLoaded", () => {
    // Theme toggle
    const themeBtn = document.getElementById("theme-toggle");
    if (themeBtn) {
      const updateLabel = () => {
        const cur = root.getAttribute("data-theme") || (matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light");
        themeBtn.textContent = cur === "dark" ? "Light" : "Dark";
        themeBtn.setAttribute("aria-label", cur === "dark" ? "Switch to light theme" : "Switch to dark theme");
      };
      updateLabel();
      themeBtn.addEventListener("click", () => {
        const cur = root.getAttribute("data-theme") || (matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light");
        const next = cur === "dark" ? "light" : "dark";
        root.setAttribute("data-theme", next);
        localStorage.setItem("oblivion-docs-theme", next);
        updateLabel();
      });
    }

    // Mobile drawer
    const menuBtn = document.getElementById("menu-toggle");
    const sidebar = document.getElementById("sidebar");
    if (menuBtn && sidebar) {
      menuBtn.addEventListener("click", () => {
        const open = sidebar.classList.toggle("open");
        menuBtn.setAttribute("aria-expanded", String(open));
      });
      document.addEventListener("keydown", (e) => {
        if (e.key === "Escape" && sidebar.classList.contains("open")) {
          sidebar.classList.remove("open");
          menuBtn.setAttribute("aria-expanded", "false");
        }
      });
      sidebar.querySelectorAll("a").forEach((a) => {
        a.addEventListener("click", () => {
          sidebar.classList.remove("open");
          menuBtn.setAttribute("aria-expanded", "false");
        });
      });
    }

    // Copy buttons for code blocks
    document.querySelectorAll("pre").forEach((pre) => {
      if (pre.parentElement && pre.parentElement.classList.contains("code-block")) return;
      const wrap = document.createElement("div");
      wrap.className = "code-block";
      pre.parentNode.insertBefore(wrap, pre);
      wrap.appendChild(pre);

      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "copy-btn";
      btn.textContent = "Copy";
      btn.setAttribute("aria-label", "Copy code to clipboard");
      btn.addEventListener("click", () => {
        const text = pre.innerText.trimEnd();
        navigator.clipboard.writeText(text).then(
          () => {
            btn.textContent = "Copied";
            setTimeout(() => { btn.textContent = "Copy"; }, 1600);
          },
          () => {
            btn.textContent = "Error";
            setTimeout(() => { btn.textContent = "Copy"; }, 1600);
          }
        );
      });
      wrap.appendChild(btn);
    });
  });
})();
