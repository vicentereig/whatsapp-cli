import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { after, before, test } from "node:test";
import { chromium } from "playwright";

const site = "https://oss.vicente.services/whatsapp-cli/";
const root = new URL("../../website/", import.meta.url);
let browser;
before(async () => { browser = await chromium.launch(); });
after(async () => { await browser?.close(); });

async function openManual(t, width, reducedMotion = "reduce") {
  const page = await browser.newPage({ viewport: { width, height: 900 }, reducedMotion });
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  page.on("requestfailed", request => errors.push(request.url()));
  t.after(async () => {
    await page.close();
    assert.deepEqual(errors, []);
  });

  // Exercise the production URL layout without accessing the network.
  await page.route("**/*", route => {
    const url = new URL(route.request().url());
    if (!url.href.startsWith(site)) return route.abort();
    const relative = url.pathname.slice(new URL(site).pathname.length) || "index.html";
    return route.fulfill({ path: fileURLToPath(new URL(relative, root)) });
  });
  await page.goto(site);
  await page.evaluate(() => document.fonts.ready);
  return page;
}

for (const width of [320, 390, 1280]) {
  test(`manual loads at the hosted path at ${width}px`, async t => {
    const page = await openManual(t, width);
    const art = page.getByRole("img");
    assert.equal(await art.evaluate(img => img.naturalWidth), 1254);
    const image = await art.boundingBox();
    const title = await page.getByRole("heading", { level: 1 }).boundingBox();
    if (width < 800) assert.ok(image.y > title.y + title.height);
    else assert.ok(image.x >= title.x + title.width);
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));

    const social = await page.locator('[property="og:image"]').getAttribute("content");
    assert.equal(social, await page.locator('[name="twitter:image"]').getAttribute("content"));
    assert.equal(social.split("?")[0], site + "social.png");
    assert.equal(await page.evaluate(async src => {
      const img = new Image();
      img.src = src;
      await img.decode();
      return img.naturalWidth;
    }, social), 1280);
  });
}

test("keyboard users can copy each command and read both replays without motion", async t => {
  const page = await openManual(t, 390);
  // Keep the host clipboard intact.
  await page.evaluate(() => { navigator.clipboard.writeText = async value => { window.copied = value; }; });
  for (const [id, command] of [
    ["install", "brew install vicentereig/tap/whatsapp-cli"],
    ["auth", "whatsapp-cli auth"],
    ["sync", "whatsapp-cli sync"],
  ]) {
    const button = page.locator(`[data-copy-target="${id}-cmd"]`);
    await button.press("Enter");
    assert.equal(await page.evaluate(() => window.copied), command);
    assert.equal(await button.textContent(), "Copied");
  }

  const sync = page.getByRole("tab", { name: "whatsapp-cli sync" });
  await sync.focus();
  const panel = page.getByRole("tabpanel");
  await panel.getByText(/Sync completed/).waitFor({ timeout: 1500 });
  await sync.press("ArrowRight");
  assert.match(await panel.innerText(), /media download --message-id ID/);
  assert.equal(await page.locator('[role="tab"]:focus').getAttribute("aria-selected"), "true");
  assert.equal(await page.locator(".terminal__caret").count(), 0);
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  await page.keyboard.press("ArrowLeft");
  assert.match(await panel.innerText(), /whatsapp-cli sync/);
});

test("sync replay starts when the demo scrolls into view", async t => {
  const page = await openManual(t, 1280, "no-preference");
  const demo = page.getByRole("tabpanel");
  assert.equal(await demo.innerText(), "");
  await demo.scrollIntoViewIfNeeded();
  await demo.getByText(/Starting WhatsApp sync/).waitFor({ timeout: 5000 });
  assert.doesNotMatch(await demo.innerText(), /Sync completed/);
});
