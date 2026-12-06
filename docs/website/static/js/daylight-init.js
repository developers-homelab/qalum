// Qalum Docs four-time daylight initializer.
// Runs before React hydration so the page renders in the resolved four-time
// phase (dawn | day | dusk | night) without a light/dark flash.
// Logic and solar elevation formula mirror web/console/public/appearance-init.js.
;(function () {
  var STORAGE_KEY = 'qalum.docs.daylight';
  var VALID = ['auto', 'dawn', 'day', 'dusk', 'night'];
  var BACKGROUNDS = {
    dawn: '#eef3f8',
    day: '#e9f4fc',
    dusk: '#232033',
    night: '#13233b',
  };
  var DARK_PHASES = { dusk: true, night: true };

  // Representative coordinates for major IANA time zones (subset + regional coverage).
  var timeZonePoints = {
    'Asia/Taipei': [25.05, 121.5],
    'Asia/Tokyo': [35.6544, 139.7447],
    'Asia/Seoul': [37.55, 126.9667],
    'Asia/Hong_Kong': [22.2833, 114.15],
    'Asia/Shanghai': [31.2333, 121.4667],
    'Asia/Singapore': [1.2833, 103.85],
    'Asia/Bangkok': [13.75, 100.5167],
    'Asia/Manila': [14.5867, 120.9678],
    'Asia/Jakarta': [-6.1667, 106.8],
    'Asia/Ho_Chi_Minh': [10.75, 106.6667],
    'Asia/Kolkata': [22.5333, 88.3667],
    'Asia/Dubai': [25.3, 55.3],
    'Asia/Jerusalem': [31.7806, 35.2239],
    'Europe/London': [51.5083, -0.1253],
    'Europe/Paris': [48.8667, 2.3333],
    'Europe/Berlin': [52.5, 13.3667],
    'Europe/Amsterdam': [52.3667, 4.9],
    'Europe/Zurich': [47.3833, 8.5333],
    'Europe/Madrid': [40.4, -3.6833],
    'Europe/Rome': [41.9, 12.4833],
    'Europe/Stockholm': [59.3333, 18.05],
    'Europe/Warsaw': [52.25, 21],
    'Europe/Kyiv': [50.4333, 30.5167],
    'America/New_York': [40.7142, -74.0064],
    'America/Chicago': [41.85, -87.65],
    'America/Denver': [39.7392, -104.9842],
    'America/Los_Angeles': [34.0522, -118.2428],
    'America/Toronto': [43.65, -79.3833],
    'America/Vancouver': [49.2667, -123.1167],
    'America/Sao_Paulo': [-23.5333, -46.6167],
    'America/Mexico_City': [19.4, -99.15],
    'Australia/Sydney': [-33.8667, 151.2167],
    'Australia/Melbourne': [-37.8167, 144.9667],
    'Pacific/Auckland': [-36.8667, 174.7667],
    'Pacific/Honolulu': [21.3069, -157.8583],
    'UTC': [0, 0],
  };

  function sunPhase(time, lat, lon) {
    var day = 864e5;
    var rad = Math.PI / 180;
    var year = new Date(time).getUTCFullYear();
    var start = Date.UTC(year, 0, 1);
    var g =
      (2 * Math.PI * ((time - start) / day)) /
      ((Date.UTC(year + 1, 0, 1) - start) / day);
    var eqtime =
      229.18 *
      (0.000075 +
        0.001868 * Math.cos(g) -
        0.032077 * Math.sin(g) -
        0.014615 * Math.cos(2 * g) -
        0.040849 * Math.sin(2 * g));
    var decl =
      0.006918 -
      0.399912 * Math.cos(g) +
      0.070257 * Math.sin(g) -
      0.006758 * Math.cos(2 * g) +
      0.000907 * Math.sin(2 * g) -
      0.002697 * Math.cos(3 * g) +
      0.00148 * Math.sin(3 * g);
    var hour =
      (((((((time % day) + day) % day) / 6e4 + eqtime) / 4 + lon - 180) % 360) +
        540) %
        360 -
      180;
    var phi = lat * rad;
    var cosZenith =
      Math.sin(phi) * Math.sin(decl) +
      Math.cos(phi) * Math.cos(decl) * Math.cos(hour * rad);
    var elevation = 90 - Math.acos(Math.max(-1, Math.min(1, cosZenith))) / rad;
    return elevation < -6
      ? 'night'
      : elevation >= 6
        ? 'day'
        : hour < 0
          ? 'dawn'
          : 'dusk';
  }

  function clockPhase(now) {
    var hour = now.getHours() + now.getMinutes() / 60 + now.getSeconds() / 3600;
    if (hour < 5 || hour >= 21) return 'night';
    if (hour < 8) return 'dawn';
    if (hour < 17) return 'day';
    return 'dusk';
  }

  function resolveAuto(now) {
    try {
      var zone = Intl.DateTimeFormat().resolvedOptions().timeZone || '';
      var pt = timeZonePoints[zone];
      if (pt) return sunPhase(now.getTime(), pt[0], pt[1]);
    } catch (_) {
      // Fall back to local clock boundaries.
    }
    return clockPhase(now);
  }

  window.__qalumResolveAutoPhase = resolveAuto;

  var choice = 'auto';
  try {
    var saved = localStorage.getItem(STORAGE_KEY);
    if (saved && VALID.indexOf(saved) !== -1) {
      choice = saved;
    }
  } catch (_) {}

  var phase = choice === 'auto' ? resolveAuto(new Date()) : choice;
  var theme = DARK_PHASES[phase] ? 'dark' : 'light';
  var bg = BACKGROUNDS[phase] || BACKGROUNDS.day;
  var root = document.documentElement;

  root.dataset.daylight = phase;
  root.dataset.daylightChoice = choice;
  root.dataset.theme = theme;
  root.style.backgroundColor = bg;
  root.style.colorScheme = theme;

  try {
    localStorage.setItem('theme', theme);
  } catch (_) {}
})();
