// Applies the saved theme before the app loads, to avoid a flash.
// Kept as a file (not inline) so the Content-Security-Policy can forbid inline scripts.
(function () {
  var t = null;
  try {
    t = localStorage.getItem('dockerpilot-theme') || localStorage.getItem('dockpanel-theme');
  } catch (e) {}
  if (t !== 'light' && t !== 'dark') {
    t = window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
  }
  document.documentElement.setAttribute('data-theme', t);
})();
