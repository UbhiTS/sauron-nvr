// webOS displays a static PNG before the TV app can run any JavaScript.
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const { chromium } = require("playwright");

async function render(version, output) {
  if (!/^\d+\.\d+\.\d+$/.test(version) || !output) throw Error("Expected X.Y.Z and a PNG output path");
  const logo = readFileSync(join(__dirname, "../tv-webos/assets/sauron-eye-logo.png")).toString("base64");
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage({ viewport: { width: 1920, height: 1080 }, offline: true });
    await page.setContent(`<!doctype html><meta charset="utf-8">
      <style>
        body { margin: 0; text-align: center; background: #000; color: #ffedc5 }
        main { height: 1080px; background: radial-gradient(ellipse 560px 360px at 50% 480px, #3b0d04, #170500 57%, transparent) }
        img { display: block; margin: auto; padding-top: 82px; width: 772px }
        h1 { margin: -54px 0 0; font: bold 40px/50px Georgia, serif; letter-spacing: 4px }
        span { color: #ff8d1b }
        footer { margin-top: 10px; color: #c7cdd3; font: bold 22px/28px Consolas, monospace; letter-spacing: 3px }
      </style>
      <main>
        <img alt="" src="data:image/png;base64,${logo}">
        <h1>SAURON <span>NVR</span></h1>
        <footer>v${version}</footer>
      </main>`);
    await page.locator("img").evaluate(img => img.decode());
    if (await page.locator("footer").innerText() !== "v" + version) throw Error("Wrong splash version");
    await page.screenshot({ path: output });
  } finally {
    await browser.close();
  }
}

render(...process.argv.slice(2)).catch(error => { console.error(error.message); process.exitCode = 1; });
