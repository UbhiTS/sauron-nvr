/* Sauron NVR - LG webOS Platform Bridge (ES5 / Chromium 38 Safe) */
(function (global) {
  "use strict";

  var isWebOS =
    typeof global.PalmServiceBridge === "function" ||
    typeof global.PalmSystem === "object" ||
    /Web0S|webOS|NetCast/i.test((global.navigator && global.navigator.userAgent) || "");

  function platformBack() {
    try {
      if (global.PalmSystem && typeof global.PalmSystem.platformBack === "function") {
        global.PalmSystem.platformBack();
        return true;
      }
    } catch (_) {}
    return false;
  }

  global.SauronWebOS = {
    isWebOS: function () { return isWebOS; },
    exitApp: function () {
      if (isWebOS) {
        try { global.close(); } catch (_) {}
        setTimeout(platformBack, 250);
        return true;
      }
      try { global.close(); } catch (_) {}
      return false;
    }
  };
})(window);
