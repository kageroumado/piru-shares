// The page as a reader meets it: what a session shows, the scrubber, the two layouts, the
// theme, the two languages, the offline link, and a phone's width.
import { test, expect, apiRequests } from "./fixture.mjs";
import { evening } from "../demo.mjs";
import { offlineFragment, vectors } from "../helpers.mjs";
import { PAGE_HEADERS } from "../server.mjs";

const START = 1798321620;

test("the page and its assets arrive under the binary's headers", async ({ page, server, publish, watch }) => {
  const responses = [];
  page.on("response", (response) => responses.push(response));
  await page.goto(publish(evening()).url);
  await expect(page.locator(".session-head")).toBeVisible();
  const served = responses.filter((response) => !new URL(response.url()).pathname.startsWith("/api/"));
  expect(served.length).toBeGreaterThanOrEqual(7);
  for (const response of served) {
    expect(response.status()).toBe(200);
    expect(response.headers()["content-security-policy"]).toBe(PAGE_HEADERS["Content-Security-Policy"]);
    expect(new URL(response.url()).origin).toBe(server.origin);
  }

  // The policy is in force, and the test's watch sees what it blocks.
  const blocked = await page.evaluate(async () => {
    // Trusted Types refuse the script's text itself; a browser without them refuses to run it.
    const script = document.createElement("script");
    try {
      script.textContent = "window.__xss.push('inline')";
      document.body.append(script);
    } catch {}
    const style = document.createElement("style");
    style.textContent = "body { display: none }";
    document.head.append(style);
    const image = new Image();
    image.src = "data:image/gif;base64,R0lGODlhAQABAAAAACw=";
    document.body.append(image);
    await fetch("https://example.org/").catch(() => {});
    await new Promise((resolve) => setTimeout(resolve, 100));
    return { ran: window.__xss, violations: window.__violations.map((line) => line.split(" ")[0]), shown: getComputedStyle(document.body).display };
  });
  expect(blocked.ran).toEqual([]);
  expect(blocked.shown).not.toBe("none");
  expect(blocked.violations).toEqual(expect.arrayContaining(["style-src-elem", "img-src", "connect-src"]));
  expect(blocked.violations.some((directive) => directive === "script-src-elem" || directive === "require-trusted-types-for")).toBe(true);
  expect(watch.requests.filter((url) => !url.startsWith(server.origin))).toEqual([]);
});

test("the head names no session", async ({ page, publish, watch }) => {
  await page.goto(publish(evening()).url);
  await expect(page.locator("h1")).toHaveText("Saturday at the lake");
  const head = await page.evaluate(() => ({
    title: document.title,
    metas: Object.fromEntries([...document.querySelectorAll("meta[name], meta[property]")].map((node) => [node.getAttribute("name") ?? node.getAttribute("property"), node.content])),
    html: document.head.innerHTML,
  }));
  expect(head.title).toBe("Shared Piru Session");
  expect(head.metas.robots).toBe("noindex, nofollow, noarchive");
  expect(head.metas.referrer).toBe("no-referrer");
  expect(head.metas["og:title"]).toBe("Shared Piru Session");
  expect(head.metas["twitter:title"]).toBe("Shared Piru Session");
  expect(head.metas["og:image"]).toBeUndefined();
  expect(head.metas["apple-itunes-app"]).toBe("app-id=6816091306");
  for (const word of ["Saturday", "2-MMC", "Caffeine", "lake"]) expect(head.html).not.toContain(word);
  await watch.clean();
});

test("the protocol's vector opens and shows the whole session", async ({ page, server, watch }) => {
  const vector = vectors.seal[0];
  server.put(vector.id, Buffer.from(vector.wireBase64, "base64"));
  await page.goto(`${server.origin}/s/${vector.id}#${vector.key}`);
  await expect(page.locator("h1")).toHaveText("Saturday session");
  await expect(page.locator("#foot-estimate")).toHaveText("Model estimate · not medical advice");
  await expect(page.locator(".meta")).toHaveText("T+ counts from the first dose");
  // With no clock there is no Now: the scrubber starts at the peak and says so.
  await expect(page.locator(".scrub-note")).toHaveText("Session peak");
  await expect(page.locator(".scrub-clock")).toBeHidden();
  await expect(page.locator(".summary")).toHaveText("Calm, clear headspace throughout.");
  await expect(page.getByRole("heading", { name: "Class Interactions" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Pharmacokinetic Findings" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Doses and Notes" })).toBeVisible();

  // A dose with no curve is listed all the same.
  const unmodeled = page.locator(".entry-dose", { hasText: "Caffeine" });
  await expect(unmodeled).toContainText("Unknown amount");
  await expect(unmodeled).toContainText("Not modeled");
  await expect(page.locator(".entry")).toHaveCount(5);
  await expect(page.locator(".entry-note").first()).toContainText("Shulgin ++");
  await expect(page.locator(".entry-note").last()).toContainText("96 bpm");

  // The measured finding is a plain table row with its source; severity words stay in the other card.
  const findings = page.locator("section.card", { has: page.getByRole("heading", { name: "Pharmacokinetic Findings" }) });
  await expect(findings.locator("tbody tr")).toHaveCount(1);
  await expect(findings.locator("a.source")).toHaveAttribute("href", "https://pubmed.ncbi.nlm.nih.gov/15784655/");
  await expect(findings.locator(".severity")).toHaveCount(0);
  await expect(findings).not.toContainText(/Caution|Unsafe|Dangerous/);
  await expect(page.locator("#foot-note")).toHaveText("Decrypted in your browser. The server holds only encrypted data.");
  // One Get Piru link shows, as wide as the cards.
  const get = page.getByRole("link", { name: "Get Piru" });
  await expect(get).toHaveCount(1);
  await expect(get).toHaveAttribute("href", /^https:\/\/(kagerou\.glass\/get\/piru\/(ios|mac|android)\?from=share|piruapp\.com\/)$/);
  const width = (locator) => locator.evaluate((node) => node.getBoundingClientRect().width);
  expect(await width(get)).toBeCloseTo(await width(page.locator(".timeline")), 0);
  await watch.clean();
});

test("the timeline is a slider the keyboard and the pointer both move", async ({ page, publish, watch }) => {
  await page.goto(publish(evening()).url);
  const chart = page.getByRole("slider", { name: "Time in session" });
  await expect(chart).toHaveAttribute("aria-valuemin", "0");
  const max = Number(await chart.getAttribute("aria-valuemax"));
  expect(max).toBeGreaterThan(3600);

  await chart.focus();
  await page.keyboard.press("Home");
  await expect(chart).toHaveAttribute("aria-valuenow", "0");
  await expect(page.locator(".scrub-offset")).toHaveText("T+0:00");
  await expect(page.locator(".scrub-note")).toBeHidden();
  await expect(chart).toHaveAttribute("aria-valuetext", /^T\+0:00\. /);

  await page.keyboard.press("ArrowRight");
  const step = Number(await chart.getAttribute("aria-valuenow"));
  expect(step).toBeGreaterThan(0);
  await page.keyboard.press("Shift+ArrowRight");
  expect(Number(await chart.getAttribute("aria-valuenow"))).toBeCloseTo(step * 11, 5);
  await page.keyboard.press("ArrowLeft");
  expect(Number(await chart.getAttribute("aria-valuenow"))).toBeCloseTo(step * 10, 5);
  await page.keyboard.press("End");
  await expect(chart).toHaveAttribute("aria-valuenow", String(max));
  await page.keyboard.press("ArrowRight");
  await expect(chart).toHaveAttribute("aria-valuenow", String(max));

  // T+1:30 is the redose: both substances read out, each with a phase in words.
  await page.locator("button.entry-time", { hasText: "T+1:30" }).click();
  await expect(page.locator(".scrub-offset")).toHaveText("T+1:30");
  const text = await chart.getAttribute("aria-valuetext");
  expect(text).toMatch(/^T\+1:30\. 2-MMC: \d+%, (Come-up|Peak), \d+(\.\d+)? mg in body\. Caffeine: \d+%/);
  const rows = page.locator(".readout tbody tr");
  await expect(rows).toHaveCount(3);
  await expect(rows.first()).toContainText("2-MMC");
  await expect(rows.first().locator(".readout-number").first()).toHaveText(/^\d+%$/);

  const box = await chart.boundingBox();
  await chart.hover({ position: { x: box.width * 0.25, y: box.height / 2 } });
  const quarter = Number(await chart.getAttribute("aria-valuenow"));
  expect(quarter).not.toBe(5400);
  await chart.hover({ position: { x: box.width * 0.75, y: box.height / 2 } });
  expect(Number(await chart.getAttribute("aria-valuenow"))).toBeGreaterThan(quarter);
  await watch.clean();
});

test("the two layouts show the same substances", async ({ page, publish, watch }) => {
  await page.goto(publish(evening()).url);
  const combined = page.getByRole("button", { name: "Combined" });
  const rows = page.getByRole("button", { name: "By substance" });
  await expect(combined).toHaveAttribute("aria-pressed", "true");
  await expect(page.locator(".series-line")).toHaveCount(3);
  await expect(page.locator(".row-label")).toHaveCount(0);
  const flat = (await page.locator(".plot").boundingBox()).height;

  await rows.click();
  await expect(rows).toHaveAttribute("aria-pressed", "true");
  await expect(combined).toHaveAttribute("aria-pressed", "false");
  await expect(page.locator(".series-line")).toHaveCount(3);
  await expect(page.locator(".row-label")).toHaveText(["2-MMC", "Caffeine", "Propranolol"]);
  expect((await page.locator(".plot").boundingBox()).height).toBeGreaterThan(flat);
  await watch.clean();
});

test("marks say what they mean without their color", async ({ page, publish, watch }) => {
  await page.goto(publish(evening()).url);
  // Severity is a count of filled marks beside its word.
  const warnings = page.locator(".warning");
  await expect(warnings.nth(0).locator(".severity")).toHaveText("Caution");
  await expect(warnings.nth(0).locator(".pip-on")).toHaveCount(1);
  await expect(warnings.nth(1).locator(".severity")).toHaveText("Unsafe");
  await expect(warnings.nth(1).locator(".pip-on")).toHaveCount(2);
  await expect(warnings.nth(1).locator(".pip")).toHaveCount(3);

  // A curve that shows timing only says so where a percentage would be, beside its phase and amount.
  await page.locator("button.entry-time", { hasText: "T+3:00" }).click();
  const timingOnly = page.locator(".readout tbody tr", { hasText: "Propranolol" });
  await expect(timingOnly.locator(".readout-number").first()).toHaveText("Timing only");
  await expect(timingOnly.locator(".readout-phase")).toHaveText("Peak");
  await expect(timingOnly.locator(".readout-amount")).toHaveText(/^\d+(\.\d+)? mg$/);
  expect(await page.getByRole("slider").getAttribute("aria-valuetext")).toMatch(/Propranolol: Timing only, Peak, [\d.]+ mg in body/);
  // The readout carries no caption explaining the chart.
  await expect(page.locator(".readout-note")).toHaveCount(0);

  // A dose with no curve is an open mark in the list, as on the timeline.
  await expect(page.locator(".entry-dose", { hasText: "Magnesium glycinate" }).locator(".entry-mark-open")).toHaveCount(1);
  await expect(page.locator(".entry-mark-open")).toHaveCount(1);
  await expect(page.locator(".dose-mark-open")).toHaveCount(1);
  await expect(page.locator(".entry-note", { hasText: "Check-in" })).toContainText("Worked more than usual");
  await watch.clean();
});

test("a session with one substance has no layout switch", async ({ page, server, watch }) => {
  const vector = vectors.seal[0];
  server.put(vector.id, Buffer.from(vector.wireBase64, "base64"));
  await page.goto(`${server.origin}/s/${vector.id}#${vector.key}`);
  await expect(page.locator(".session-head")).toBeVisible();
  await expect(page.getByRole("button", { name: "By substance" })).toBeHidden();
  await watch.clean();
});

test("the theme follows the system, switches for the page, and is not remembered", async ({ page, publish, watch }) => {
  const link = publish(evening());
  const background = () => page.evaluate(() => getComputedStyle(document.body).backgroundColor);
  await page.emulateMedia({ colorScheme: "dark" });
  await page.goto(link.url);
  await expect(page.locator(".session-head")).toBeVisible();
  const dark = await background();
  const button = page.getByRole("button", { name: "Switch to light mode" });
  await expect(button).toHaveText("\u2600");
  await button.click();
  await expect(page.getByRole("button", { name: "Switch to dark mode" })).toHaveText("\u263E");
  const light = await background();
  expect(light).not.toBe(dark);

  await page.reload();
  await expect(page.locator(".session-head")).toBeVisible();
  expect(await background()).toBe(dark);

  await page.emulateMedia({ colorScheme: "light" });
  expect(await background()).toBe(light);
  await expect(page.getByRole("button", { name: "Switch to dark mode" })).toBeVisible();
  await watch.clean();
});

test("reduced motion stills the live dot", async ({ page, publish, watch }) => {
  await page.clock.install({ time: new Date((START + 7500) * 1000) });
  const link = publish(evening({ startEpoch: START, live: true }));
  await page.goto(link.url);
  const animation = () => page.locator(".live-dot").evaluate((node) => getComputedStyle(node).animationName);
  expect(await animation()).not.toBe("none");
  await page.emulateMedia({ reducedMotion: "reduce" });
  expect(await animation()).toBe("none");
  await watch.clean();
});

test("a clock session that is not live says it is in progress, with no Refresh", async ({ page, publish, server, watch }) => {
  await page.clock.install({ time: new Date((START + 7500) * 1000) });
  const link = publish(evening({ startEpoch: START }));
  await page.goto(link.url);
  await expect(page.locator(".meta")).toContainText("Started Sat, Dec 26, 9:47 PM");
  await expect(page.locator(".meta-item.live")).toHaveText("In progress");
  await expect(page.getByRole("button", { name: "Refresh" })).toHaveCount(0);
  await expect(page.locator(".now-label")).toHaveText("Now");
  await expect(page.locator(".entry-clock").first()).toHaveText("9:47 PM");
  await page.clock.fastForward(5 * 60_000);
  expect(apiRequests(server, link.id)).toHaveLength(1);

  // Long after its last curve ends, it is a record: no Now line, no mark.
  await page.clock.install({ time: new Date((START + 5 * 86400) * 1000) });
  await page.reload();
  await expect(page.locator(".session-head")).toBeVisible();
  await expect(page.locator(".meta-item.live")).toBeHidden();
  await expect(page.locator(".now-label")).toBeHidden();
  await watch.clean();
});

test("an offline link is opened without asking the server for anything", async ({ page, server, watch }) => {
  const before = server.requests.filter((request) => request.path.startsWith("/api/")).length;
  await page.goto(`${server.origin}/s/#${offlineFragment(evening())}`);
  await expect(page.locator("h1")).toHaveText("Saturday at the lake");
  await expect(page.locator("#foot-note")).toHaveText("This session is carried in the link itself. Nothing was requested from a server.");
  await expect(page.locator(".entry")).toHaveCount(9);
  expect(server.requests.filter((request) => request.path.startsWith("/api/")).length).toBe(before);
  expect(watch.requests.filter((url) => url.includes("/api/"))).toEqual([]);

  await page.goto(`${server.origin}/s/#${vectors.offline.link.split("#")[1]}`);
  await expect(page.locator(".session-head")).toBeVisible();
  await watch.clean();
});

test.describe("in Chinese", () => {
  test.use({ locale: "zh-CN" });

  test("the page's own words are Simplified Chinese and the session's are as written", async ({ page, publish, server, watch }) => {
    await page.goto(publish(evening()).url);
    await expect(page.locator("html")).toHaveAttribute("lang", "zh-Hans");
    await expect(page.locator("h1")).toHaveText("Saturday at the lake");
    await expect(page.locator("#foot-estimate")).toHaveText("模型估算 · 不构成医疗建议");
    await expect(page.getByRole("link", { name: "获取 Piru" })).toBeVisible();
    await expect(page.getByRole("heading", { name: "类别相互作用" })).toBeVisible();
    await expect(page.getByRole("heading", { name: "药代动力学发现" })).toBeVisible();
    await expect(page.getByRole("button", { name: "复制为 Markdown" })).toBeVisible();
    await expect(page.getByRole("button", { name: "按物质" })).toBeVisible();
    await expect(page.locator(".severity").first()).toHaveText("谨慎");
    await expect(page.locator(".note-text").first()).toHaveText("First warmth in the chest. Music sounds wider.");
    expect(await page.title()).toBe("共享的 Piru 场次");

    await page.goto(`${server.origin}/s/AAAAAAAAAAAAAAAA`);
    await expect(page.getByRole("alert")).toHaveText("此链接不完整。复制完整链接，包括 # 之后的全部内容。");
    await watch.clean();
  });
});

test.describe("on a phone", () => {
  test.use({ viewport: { width: 375, height: 812 }, hasTouch: true });

  test("nothing is wider than the screen, and a touch scrubs", async ({ page, publish, watch }) => {
    await page.clock.install({ time: new Date((START + 7500) * 1000) });
    await page.goto(publish(evening({ startEpoch: START, live: true })).url);
    await expect(page.locator(".session-head")).toBeVisible();
    const overflow = () => page.evaluate(() => {
      const width = document.documentElement.clientWidth;
      return [...document.querySelectorAll("body *")]
        .filter((node) => !node.closest("svg") && node.getBoundingClientRect().right > width + 0.5)
        .map((node) => `${node.localName}.${node.className}`);
    });
    expect(await overflow()).toEqual([]);
    await page.getByRole("button", { name: "By substance" }).click();
    expect(await overflow()).toEqual([]);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(375);

    const chart = page.getByRole("slider");
    const box = await chart.boundingBox();
    await page.touchscreen.tap(box.x + box.width * 0.8, box.y + box.height / 2);
    const tapped = Number(await chart.getAttribute("aria-valuenow"));
    expect(tapped).toBeGreaterThan(Number(await chart.getAttribute("aria-valuemax")) * 0.6);
    await watch.clean();
  });
});
