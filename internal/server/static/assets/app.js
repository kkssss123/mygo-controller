(function () {
  "use strict";
  var form = document.getElementById("start-form");
  var btn = document.getElementById("start-btn");
  if (!form || !btn) return;
  var label = btn.textContent;

  function reset() {
    btn.disabled = false;
    btn.classList.remove("is-loading");
    btn.textContent = label;
    form.removeAttribute("aria-busy");
  }

  form.addEventListener("submit", function () {
    // Disable after the submit event so the form data is still sent.
    setTimeout(function () {
      btn.disabled = true;
      btn.classList.add("is-loading");
      btn.textContent = "Starting environment...";
      form.setAttribute("aria-busy", "true");
    }, 0);
  });

  // Restore the button when returning via the back/forward cache.
  window.addEventListener("pageshow", function (e) {
    if (e.persisted) reset();
  });
})();
