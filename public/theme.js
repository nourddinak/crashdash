// Loaded in <head> without defer so the saved theme and sidebar state apply before first paint.
(function () {
  try {
    var t = localStorage.getItem('theme');
    // Light is the default; only a saved "dark" choice changes it.
    if (t === 'dark') document.documentElement.dataset.theme = 'dark';
    if (localStorage.getItem('sidebar') === 'mini') document.documentElement.dataset.sidebar = 'mini';
  } catch (_) { /* storage blocked */ }
})();
