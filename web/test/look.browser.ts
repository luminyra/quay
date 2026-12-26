/*
 * Builds the console and opens it on the made-up data of look/, under the
 * policy it is served with: every page in both languages and schemes, at three
 * widths, through axe; its other states; and what people come to do, from
 * finding where an address goes to publishing and rolling back.
 *
 *   pnpm exec playwright install chromium && pnpm test:browser
 */
import assert from "node:assert/strict";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import path from "node:path";
import { after, before, describe, test } from "node:test";
import { type Browser, type BrowserContextOptions, chromium, type Page } from "playwright";
import { build, preview, type PreviewServer } from "vite";

const axe = await readFile(createRequire(import.meta.url).resolve("axe-core/axe.min.js"), "utf8");
const pages = ["", "routes", "routes/weir-models", "routes/~new", "clusters", "clusters/weir", "providers", "providers/ward", "draft", "revisions", "revisions/6", "revisions/1", "gateways", "audit", "audit?kind=route&from=2026-01-01", "nowhere"];
const looks = [
  { locale: "en-US", colorScheme: "light", viewport: { width: 1440, height: 900 } },
  { locale: "zh-CN", colorScheme: "light", viewport: { width: 1024, height: 768 } },
  { locale: "zh-CN", colorScheme: "dark", viewport: { width: 390, height: 844 } },
  { locale: "en-US", colorScheme: "dark", viewport: { width: 1440, height: 900 } },
] satisfies BrowserContextOptions[];

let browser: Browser;
let server: PreviewServer;
let base: string;
let dist: string;
before(async () => {
  const configFile = path.join(import.meta.dirname, "../look/vite.config.ts");
  dist = await mkdtemp(path.join(tmpdir(), "quay-look-"));
  const options = { configFile, logLevel: "error", build: { outDir: dist, emptyOutDir: true, reportCompressedSize: false } } as const;
  await build(options);
  [browser, server] = await Promise.all([chromium.launch(), preview({ ...options, preview: { port: 0 } })]);
  base = `http://127.0.0.1:${(server.httpServer.address() as { port: number }).port}`;
});
after(async () => {
  await browser.close();
  await server.close();
  await rm(dist, { recursive: true });
});

// open is a new browser at a page of the console, signed in with a key, with
// what went wrong.
async function open(address: string, look: BrowserContextOptions = {}, state = "") {
  const context = await browser.newContext({ locale: "en-US", reducedMotion: "reduce", ...look });
  if (state) await context.addCookies([{ name: "look", value: state, url: base }]);
  const page = await context.newPage();
  const problems: string[] = [];
  page.on("console", (m) => m.type() === "error" && !/status of [45]/.test(m.text()) && problems.push(m.text()));
  page.on("pageerror", (e) => problems.push(e.message));
  await page.addInitScript(() => sessionStorage.setItem("quay.credential", JSON.stringify({ kind: "key", token: "look" })));
  await page.goto(`${base}/#/${address}`);
  await page.locator(state === "slow" ? "[data-slot=sidebar-wrapper] h1" : "h1:not([role=status] *)").first().waitFor({ state: "attached" });
  return { page, problems, close: () => context.close() };
}

async function audit(page: Page): Promise<string[]> {
  await page.waitForFunction(() => document.getAnimations().every((a) => a.playState !== "running" || a.effect?.getTiming().iterations === Infinity));
  // Through the debugger, as the page's policy lets no other script in.
  await page.evaluate(axe);
  return page.evaluate(async () => {
    // @ts-expect-error axe is a global of the script above.
    const { violations } = await axe.run(document, {
      runOnly: ["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa", "best-practice"],
      // Without a skip link, axe takes a page below the fold of the sidebar,
      // whose address is in the hash, for one.
      rules: { "target-size": { enabled: false }, "skip-link": { enabled: false }, region: { enabled: !document.querySelector("[role=menu],[role=listbox],[data-sonner-toast]") } },
    });
    // Scrolled out of sight in a dialog, a link to a page, whose address begins
    // with a hash, is taken for a skip link.
    const route = (v: { id: string }, n: { html: string }) => v.id === "skip-link" && /href="[^"]*#\//.test(n.html);
    return violations.flatMap((v: { id: string; nodes: { target: string[]; html: string; failureSummary: string }[] }) => v.nodes.filter((n) => !route(v, n)).map((n) => `${v.id} ${n.target}: ${n.failureSummary.split("\n")[1]}`));
  });
}

async function sound({ page, problems }: { page: Page; problems: string[] }) {
  // An address of a record opens it over its list.
  if (/#\/(routes|clusters|providers|revisions)\/[^/?]/.test(page.url())) await page.locator("[data-slot=record]").waitFor();
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "nothing runs off the side");
  assert.equal(await page.locator("h1").count(), 1, "one h1");
  assert.deepEqual(await audit(page), []);
  assert.deepEqual(problems, []);
}

describe("every page", { concurrency: 2 }, () => {
  for (const look of looks) {
    describe(`${look.locale} ${look.colorScheme} ${look.viewport.width}`, { concurrency: 3 }, () => {
      for (const address of pages) {
        test(`/${address}`, async () => {
          const opened = await open(address, look);
          await opened.page.waitForLoadState("networkidle");
          await sound(opened);
          await opened.close();
        });
      }
      for (const state of ["empty", "error", "slow", "broken", "viewer"]) {
        test(`when the control plane is ${state}`, async () => {
          for (const address of ["", "routes", "draft", ...(state === "viewer" ? ["routes/weir-models"] : [])]) {
            const opened = await open(address, look, state);
            if (state !== "slow") await opened.page.waitForLoadState("networkidle");
            await sound(opened);
            await opened.close();
          }
        });
      }
    });
  }
});

const node = (page: Page, name: RegExp) => page.getByRole("button", { name }).first();

describe("what people come to do", () => {
  test("an address says which route takes it, and which takes other methods", async () => {
    const { page, close } = await open("");
    const box = page.getByRole("textbox", { name: "Search, or paste an address" });
    await box.fill("https://weir.harbor.example.com/v1/messages");
    await page.getByText("POST goes to weir-messages.").waitFor();
    await page.getByRole("link", { name: "weir-models", exact: true }).waitFor();
    await box.fill("https://ward.harbor.example.com/nothing/here?x=1");
    await page.getByRole("link", { name: "ward-console", exact: true }).waitFor();
    await close();
  });

  test("an address that no route takes leads to a new route with it filled in", async () => {
    const { page, close } = await open("routes");
    await page.getByRole("textbox", { name: "Search, or paste an address" }).fill("https://pay.harbor.example.com/v2");
    await page.getByRole("link", { name: "Make a route for it" }).click();
    await page.getByLabel("Hosts").waitFor();
    assert.equal(await page.getByLabel("Hosts").inputValue(), "pay.harbor.example.com");
    assert.equal(await page.getByLabel("Path", { exact: true }).inputValue(), "/v2");
    // The picture follows the form, and says what is missing.
    await node(page, /^No cluster yet/).waitFor();
    await page.getByRole("button", { name: "Public", exact: true }).click();
    await node(page, /^Public.*No rate limit/).waitFor();
    await close();
  });

  test("a step of a route leads to its settings, and the focus with it", async () => {
    const { page, close } = await open("routes/weir-models");
    await node(page, /^service-keys/).focus();
    await page.keyboard.press("Enter");
    await page.getByRole("button", { name: "Change limits" }).press("Enter");
    await page.waitForFunction(() => document.activeElement?.closest("section")?.getAttribute("aria-label") === "Rate limits");
    await close();
  });

  test("the draft shows where requests move, before and after", async () => {
    const { page, close } = await open("draft");
    const flow = page.getByRole("region", { name: "What moves" });
    await flow.getByText("100→90%").waitFor();
    await flow.getByRole("button", { name: "Before" }).click();
    await flow.getByText("100→90%").waitFor({ state: "detached" });
    assert.equal(await node(page, /^weir-next/).count(), 0);
    await flow.getByRole("button", { name: "After" }).click();
    await node(page, /^weir-next/).waitFor();
    assert.equal(await node(page, /^\/v1\/events/).count(), 0);
    await close();
  });

  // This one changes what the server keeps, and puts it back.
  test("a draft is published with a message made of its changes, and rolled back from the list", async () => {
    const { page, problems, close } = await open("draft");
    await page.getByRole("button", { name: "Publish", exact: true }).click();
    const dialog = page.getByRole("dialog");
    assert.equal(await dialog.getByLabel("Message").inputValue(), "Change route auth-token, weir-models; Remove route mast-events; Add cluster weir-next");
    assert.deepEqual(await audit(page), []);
    await dialog.getByRole("button", { name: "Publish" }).click();
    await page.getByRole("heading", { name: "Revision 7" }).waitFor();
    await page.goto(`${base}/#/revisions`);
    await page.getByRole("button", { name: "Roll back to revision 6" }).click();
    await dialog.getByText("4 changes against the active revision:").waitFor();
    assert.deepEqual(await audit(page), []);
    await dialog.getByRole("button", { name: "Roll back" }).click();
    await page.getByRole("heading", { name: "Revision 8" }).waitFor();
    await page.request.get(`${base}/look/reset`);
    assert.deepEqual(problems, []);
    await close();
  });

  // This one changes the draft, and puts it back.
  test("a cluster is deleted from its row, once confirmed, and can be restored there", async () => {
    const { page, problems, close } = await open("clusters");
    const row = page.getByRole("row", { name: /quay-control/ });
    await row.getByText("1 route", { exact: true }).waitFor();
    const remove = async () => {
      await page.getByRole("button", { name: "Actions for quay-control" }).click();
      await page.getByRole("menuitem", { name: "Delete" }).click();
      await page.getByRole("alertdialog").getByText("quay-control").first().waitFor();
    };
    await remove();
    assert.deepEqual(await audit(page), []);
    await page.getByRole("alertdialog").getByRole("button", { name: "Cancel" }).click();
    assert.equal(await row.getByRole("button", { name: "Restore" }).count(), 0, "nothing goes unconfirmed");
    await remove();
    await page.getByRole("alertdialog").getByRole("button", { name: "Delete" }).click();
    await row.getByRole("button", { name: "Restore" }).waitFor();
    await page.request.get(`${base}/look/reset`);
    assert.deepEqual(problems, []);
    await close();
  });

  test("the audit log is narrowed by its filters, which stay in the address", async () => {
    const { page, problems, close } = await open("audit?kind=route");
    const rows = page.locator("tbody tr");
    const shown = (n: number) => page.waitForFunction((n) => document.querySelectorAll("tbody tr").length === n, n);
    await shown(3);
    await page.getByRole("textbox", { name: "Who" }).fill("aki");
    await shown(2);
    await page.getByRole("combobox", { name: "Action" }).click();
    await page.getByRole("option", { name: "Deleted" }).click();
    await shown(1);
    assert.match(await rows.first().innerText(), /weir-legacy/);
    assert.deepEqual(Object.fromEntries(new URLSearchParams(page.url().split("?")[1])), { actor: "aki", action: "delete", kind: "route" });
    await page.reload();
    await shown(1);
    await page.getByRole("textbox", { name: "Name" }).fill("nothing");
    await page.getByText("No matches").waitFor();
    await page.getByRole("button", { name: "Clear" }).click();
    await shown(8);
    // A client policy has no page here: its name leads nowhere.
    assert.equal(await rows.filter({ hasText: "Client policy" }).getByRole("link").count(), 0);
    // A day asks for its first moment and for that of the day after.
    const [asked] = await Promise.all([page.waitForRequest((r) => r.url().includes("/v1/audit") && r.url().includes("from=")), page.goto(`${base}/#/audit?from=2026-03-01&to=2026-03-01`)]);
    const q = new URL(asked.url()).searchParams;
    assert.equal(Date.parse(q.get("to")!) - Date.parse(q.get("from")!), 86_400_000);
    assert.deepEqual(problems, []);
    await close();
  });

  test("a gateway that is behind is a warning, and no alarm", async () => {
    const { page, close } = await open("gateways");
    const color = (of: string) => page.locator(of).first().evaluate((e) => getComputedStyle(e).color);
    await page.getByRole("table").getByText("Behind").waitFor();
    assert.equal(await page.locator("main .text-2xl, main [class*=text-\\[1\\.375rem\\]]").filter({ hasText: /^1$/ }).locator(".text-warning").count(), 1);
    assert.notEqual(await color(".text-warning"), await color("h1"));
    await close();
  });

  test("somebody without a role is told which ones count", async () => {
    const { page, close } = await open("", {}, "denied");
    await page.getByText("quay.viewer").first().waitFor();
    await close();
  });

  test("a failure says why in the console's language", async () => {
    for (const [locale, words] of [["zh-CN", "控制平面出错了，原因在它的日志里。"], ["en-US", "Something went wrong in the control plane. Its log says what."]] as const) {
      const { page, close } = await open("draft", { locale }, "error");
      await page.getByText(words).first().waitFor();
      await close();
    }
  });

  test("no connection is said in the console's language, not the browser's", async () => {
    for (const [locale, words] of [["zh-CN", "连不上服务器。请检查网络，并确认控制平面正在运行，然后重试。"], ["en-US", "The server cannot be reached. Check your network and that the control plane is running, then try again."]] as const) {
      for (const path of ["**/v1/draft", "**/config.json"]) {
        const { page, close } = await open("overview", { locale });
        await page.route(path, (route) => route.abort("internetdisconnected"));
        await page.goto(`${base}/#/draft`);
        await page.reload();
        await page.getByText(words).first().waitFor();
        assert.equal(await page.getByText("Failed to fetch").count(), 0, path);
        await close();
      }
    }
  });

  test("the flow of routes cuts no name on a small laptop", async () => {
    const { page, close } = await open("routes");
    for (const width of [1024, 1280]) {
      await page.setViewportSize({ width, height: 900 });
      await node(page, /^auth\.harbor\.example\.com/).waitFor();
      // The columns settle once what stands beside the names is measured.
      await page.waitForTimeout(200);
      const cut = await page.locator("[data-tone] > span > span:first-child").evaluateAll((els) => els.filter((e) => e.scrollWidth > e.clientWidth || e.scrollHeight > e.clientHeight).map((e) => e.textContent));
      assert.deepEqual(cut, [], `${width}`);
    }
    await close();
  });

  test("the flow of routes goes by the arrows, and a node gives the focus back", async () => {
    const { page, close } = await open("routes");
    await node(page, /^auth\.harbor\.example\.com/).focus();
    await page.keyboard.press("ArrowRight");
    const at = await page.evaluate(() => document.activeElement?.textContent ?? "");
    assert.match(at, /Routes/);
    await page.keyboard.press("Enter");
    await page.getByRole("dialog").waitFor();
    assert.deepEqual(await audit(page), []);
    await page.keyboard.press("Escape");
    await page.waitForFunction((was) => document.activeElement?.textContent === was, at);
    await close();
  });
});
