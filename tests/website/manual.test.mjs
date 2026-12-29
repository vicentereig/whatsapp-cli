import assert from "node:assert/strict";
import { join } from "node:path";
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

    await page.getByRole("tab", { name: "Events and polls" }).click();
    const panel = page.getByRole("tabpanel", { name: "Events and polls" });
    const replay = await panel.innerText();
    assert.ok(replay.startsWith("$ " + await page.locator("#search-cmd").innerText()));
    assert.match(replay, /# Sunday ride at East Gate/);
    assert.match(replay, /\$ whatsapp events list[\s\S]*Starts .*\+01:00[\s\S]*RSVPs unavailable \(total: null\)/);
    assert.match(replay, /\$ whatsapp polls list[\s\S]*8 observed voters[\s\S]*River path .*votes/);
    assert.match(await page.locator("#demo .caption").innerText(), /Illustrative.*fictional.*summarize/);
    assert.ok(await panel.evaluate(el => el.scrollWidth <= el.clientWidth));
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    const searchFlags = page.getByRole("row", { name: /^messages search/ }).locator("td code span");
    assert.deepEqual(await searchFlags.evaluateAll(flags => flags.map(flag => flag.getClientRects().length)),
      [1, 1, 1, 1], "Each search flag should wrap with its argument");
    if (process.env.WEBSITE_SCREENSHOTS) {
      await page.screenshot({
        path: join(process.env.WEBSITE_SCREENSHOTS, `manual-${width}.png`),
        fullPage: true,
      });
    }
  });
}

test("keyboard users can copy each command and read both replays without motion", async t => {
  const page = await openManual(t, 390);
  // Keep the host clipboard intact.
  await page.evaluate(() => { navigator.clipboard.writeText = async value => { window.copied = value; }; });
  for (const [id, command] of [
    ["install", "brew install vicentereig/tap/whatsapp-cli"],
    ["auth", "whatsapp auth"],
    ["sync", "whatsapp sync"],
    ["search", 'whatsapp messages search --query "East Gate"'],
    ["upgrade", "brew upgrade vicentereig/tap/whatsapp-cli"],
  ]) {
    const button = page.locator(`[data-copy-target="${id}-cmd"]`);
    await button.press("Enter");
    assert.equal(await page.evaluate(() => window.copied), command);
    assert.equal(await button.textContent(), "Copied");
    assert.equal(await page.getByRole("status").innerText(), "Copied " + command);
  }

  const sync = page.getByRole("tab", { name: "whatsapp sync" });
  await sync.focus();
  const panel = page.getByRole("tabpanel");
  await panel.getByText(/Sync completed/).waitFor({ timeout: 1500 });
  assert.match(await panel.innerText(), /whatsapp version: v1\.4\.0/);
  await sync.press("ArrowRight");
  assert.match(await panel.innerText(), /whatsapp events list/);
  assert.equal(await page.locator('[role="tab"]:focus').getAttribute("aria-selected"), "true");
  assert.equal(await page.locator(".terminal__caret").count(), 0);
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  await page.keyboard.press("ArrowLeft");
  assert.match(await panel.innerText(), /whatsapp sync/);
});

test("clipboard denial selects the full search command for manual copying", async t => {
  const page = await openManual(t, 320);
  await page.evaluate(() => {
    navigator.clipboard.writeText = async () => { throw new Error("Denied"); };
  });
  const button = page.getByRole("button", { name: "Copy search command" });
  await button.click();
  assert.equal(await button.innerText(), "Selected");
  assert.equal(await page.evaluate(() => getSelection().toString()), 'whatsapp messages search --query "East Gate"');
  assert.match(await page.getByRole("status").innerText(), /copy shortcut/);
});

test("v1.4.0 manual links to the release and documents local discovery limits", async t => {
  const page = await openManual(t, 1280);
  const repo = "https://github.com/vicentereig/whatsapp-cli";
  await page.getByRole("link", { name: /Upgrade to v1\.4\.0/ }).click();
  assert.equal(page.url(), site + "#upgrade");
  assert.equal(await page.locator("#upgrade a").getAttribute("href"), repo + "/releases/tag/v1.4.0");
  assert.equal(await page.getByRole("link", { name: /Other install/ }).getAttribute("href"), repo + "#installation");
  assert.equal(await page.getByRole("link", { name: /Full reference/ }).getAttribute("href"), repo + "#complete-command-reference");
  assert.match(await page.locator("#upgrade").innerText(), /private backup[\s\S]*blank messages/);
  assert.match(await page.locator("#start").innerText(), /part of your history/);
  assert.match(await page.locator("#demo header").innerText(), /offline.*never send a vote or RSVP.*unknown/);
  const options = async command => page.getByRole("row").filter({
    has: page.getByRole("rowheader", { name: command, exact: true }),
  }).locator("td > code").allTextContents();
  const pagination = "[--chat JID] [--limit N] [--page N]";
  assert.deepEqual(await options("messages search"), ["--query TEXT " + pagination]);
  assert.match(await page.locator("#demo header").innerText(), /partial.*null.*unknown.*RSVPs require readable history/);
  assert.match(await page.getByRole("row", { name: /^events list/ }).innerText(), /scheduled start.*timestamp.*inclusive.*exclusive.*unknown starts/);
  assert.deepEqual(await options("events list"), [pagination, "[--after TIME] [--before TIME]"]);
  assert.deepEqual(await options("polls list"), [pagination]);
});

test("sync replay starts when the demo scrolls into view", async t => {
  const page = await openManual(t, 1280, "no-preference");
  const demo = page.getByRole("tabpanel");
  assert.equal(await demo.innerText(), "");
  await demo.scrollIntoViewIfNeeded();
  await demo.getByText(/Starting WhatsApp sync/).waitFor({ timeout: 5000 });
  assert.doesNotMatch(await demo.innerText(), /Sync completed/);
});
