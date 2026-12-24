// Keeps the console scrolled to the newest line unless the user scrolled up, and caps its length.
(function () {
  const maxLines = 2000;

  function consoleEl() {
    return document.getElementById("console-lines");
  }

  function nearBottom(el) {
    return el.scrollHeight - el.scrollTop - el.clientHeight < 80;
  }

  let stick = true;

  document.addEventListener("scroll", function (e) {
    const el = consoleEl();
    if (el && e.target === el) {
      stick = nearBottom(el);
    }
  }, true);

  document.addEventListener("htmx:sseBeforeMessage", function () {
    const el = consoleEl();
    if (el) {
      stick = nearBottom(el);
    }
  });

  document.addEventListener("htmx:sseMessage", function () {
    const el = consoleEl();
    if (!el) {
      return;
    }
    while (el.childElementCount > maxLines) {
      el.removeChild(el.firstElementChild);
    }
    if (stick) {
      el.scrollTop = el.scrollHeight;
    }
  });

  function init() {
    const el = consoleEl();
    if (el) {
      el.scrollTop = el.scrollHeight;
      stick = true;
    }
  }

  document.addEventListener("DOMContentLoaded", init);
  document.addEventListener("htmx:load", function (e) {
    if (e.target && e.target.querySelector && e.target.querySelector("#console-lines")) {
      init();
    }
  });
})();
