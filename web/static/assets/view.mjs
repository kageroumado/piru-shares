// Everything on the page but the timeline card: the session's heading, the two interaction
// cards, elimination, the list of doses and notes, the copy buttons and the problem screen.

import {
  SHULGIN_GLYPHS, amountText, durationText, entries, groupDescriptors, httpsURL, sessionMarkdown, signed, tPlus,
  tripReportMarkdown,
} from "./core.mjs";
import { add, el, paint, sessionText } from "./dom.mjs";
import { Timeline } from "./timeline.mjs";

const SEVERITY = {
  caution: { className: "warning severity-caution", word: "severityCaution", level: 1 },
  unsafe: { className: "warning severity-unsafe", word: "severityUnsafe", level: 2 },
  dangerous: { className: "warning severity-dangerous", word: "severityDangerous", level: 3 },
};
const WORKED_WORDS = { "-1": "workedLess", 0: "workedSame", 1: "workedMore" };
const PROBLEMS = {
  notFound: "errorNotFound", incomplete: "errorIncomplete", unreadable: "errorUnreadable", newer: "errorNewer",
  tooLarge: "errorTooLarge", offline: "errorOffline", busy: "errorBusy", unsupported: "errorUnsupported",
};
const RETRYABLE = ["offline", "busy"];
const COPIED_FOR_MS = 1600;
// The site's theme marks: the sun switches to light, the moon to dark.
const THEME_GLYPHS = { light: "\u2600", dark: "\u263E" };

export class View {
  /**
   * @param t        the page's translator
   * @param actions  `refresh()` and `retry()`, called from the Live pill and the problem screen
   */
  constructor(t, actions) {
    this.t = t;
    this.actions = actions;
    this.main = document.getElementById("main");
    this.footNote = document.getElementById("foot-note");
    this.footEstimate = document.getElementById("foot-estimate");
    this.themeButton = document.getElementById("theme");
    this.themeGlyph = document.getElementById("theme-glyph");
    this.getPiru = document.getElementById("get-piru");
    this.timeline = null;
    this.model = null;
    this.sections = null;

    // Dates are worded in the page's language and keep the reader's own 12- or 24-hour clock.
    const language = t.language === "zh-Hans" ? "zh-Hans-CN" : (navigator.languages ?? []).find((tag) => /^en\b/i.test(tag)) ?? "en-US";
    const hourCycle = new Intl.DateTimeFormat(navigator.language, { hour: "numeric" }).resolvedOptions().hourCycle;
    const format = (options) => new Intl.DateTimeFormat(language, "hour" in options ? { ...options, hourCycle } : options);
    this.timeFormat = format({ hour: "numeric", minute: "2-digit" });
    this.dayTimeFormat = format({ weekday: "short", hour: "numeric", minute: "2-digit" });
    this.hourFormat = format({ hour: "numeric" });
    this.dayFormat = format({ month: "short", day: "numeric" });
    this.dateFormat = format({ weekday: "short", month: "short", day: "numeric" });

    document.getElementById("shared-from").textContent = t("sharedFrom");
    // The page holds one Get Piru link per store; the reader's device picks which one shows.
    const platform = piruPlatform(navigator);
    for (const link of this.getPiru.querySelectorAll("a")) {
      link.textContent = t("getPiru");
      link.hidden = link.dataset.platform !== platform;
    }
    this.themeButton.addEventListener("click", () => this.toggleTheme());
    matchMedia("(prefers-color-scheme: light)").addEventListener("change", () => this.showTheme());
    this.showTheme();
    this.themeButton.hidden = false;
  }

  // MARK: Theme

  theme() {
    return document.documentElement.dataset.theme ?? (matchMedia("(prefers-color-scheme: light)").matches ? "light" : "dark");
  }

  showTheme() {
    const next = this.theme() === "dark" ? "light" : "dark";
    this.themeGlyph.textContent = THEME_GLYPHS[next];
    this.themeButton.setAttribute("aria-label", this.t(next === "light" ? "toLightLabel" : "toDarkLabel"));
  }

  /** Lasts for the page: nothing is stored. */
  toggleTheme() {
    document.documentElement.dataset.theme = this.theme() === "dark" ? "light" : "dark";
    this.showTheme();
  }

  // MARK: States

  opening() {
    this.dropSession();
    const status = el("p", "status", this.t("opening"));
    status.setAttribute("role", "status");
    this.main.replaceChildren(status);
    this.clearFoot();
  }

  problem(code) {
    this.dropSession();
    const section = el("section", "problem");
    const sentence = el("h1", "problem-text", this.t(PROBLEMS[code] ?? PROBLEMS.unreadable));
    sentence.setAttribute("role", "alert");
    section.append(sentence);
    if (RETRYABLE.includes(code)) {
      const again = el("button", "button button-primary", this.t("tryAgain"));
      again.type = "button";
      again.addEventListener("click", () => this.actions.retry());
      section.append(again);
    }
    this.main.replaceChildren(section);
    this.clearFoot();
  }

  clearFoot() {
    this.footNote.textContent = "";
    this.footEstimate.textContent = "";
    this.getPiru.hidden = true;
  }

  dropSession() {
    this.timeline = null;
    this.model = null;
    this.sections = null;
  }

  /**
   * Shows a session, or replaces the one on screen with a newer copy of itself: the timeline
   * keeps its cursor, layout and focus, and the other sections are rebuilt where they stand.
   * `live` is whether the link is being polled; `nowEpoch` is the current time in seconds.
   */
  session(model, { offline, live, nowEpoch }) {
    this.model = model;
    this.live = live;
    if (this.timeline === null) {
      this.timeline = new Timeline(this.t);
      this.sections = {
        head: el("header", "session-head"),
        warnings: el("section", "card"),
        findings: el("section", "card"),
        elimination: el("section", "card"),
        entries: el("section", "entries"),
        actions: el("div", "actions"),
      };
      const { head, warnings, findings, elimination, entries: list, actions } = this.sections;
      this.main.replaceChildren(head, this.timeline.element, warnings, findings, elimination, list, actions);
    }
    this.clock = model.startEpoch === null ? null : this.clockWords(model.startEpoch);
    this.footNote.textContent = this.t(offline ? "offlineLink" : "decrypted");
    this.footEstimate.textContent = this.t("modelEstimate");
    this.getPiru.hidden = false;
    this.timeline.setModel(model, this.clock, this.nowOffset(nowEpoch));
    this.fillHead(nowEpoch);
    this.fillWarnings();
    this.fillFindings();
    this.fillElimination();
    this.fillEntries();
    this.fillActions();
  }

  /** Moves the Now line and the in-progress mark as the clock runs. */
  now(nowEpoch) {
    if (this.model === null) return;
    this.timeline.setNow(this.nowOffset(nowEpoch));
    if (this.progressMark) this.progressMark.hidden = !this.inProgress(nowEpoch);
  }

  /** What the Live pill says after a check: `upToDate`, `updated`, `failed`, or nothing. */
  refreshStatus(outcome) {
    if (!this.refreshNote) return;
    const words = { upToDate: "refreshUpToDate", updated: "refreshUpdated", failed: "refreshFailed" };
    this.refreshNote.textContent = Object.hasOwn(words, outcome) ? this.t(words[outcome]) : "";
  }

  nowOffset(nowEpoch) {
    return this.model.startEpoch === null ? null : nowEpoch - this.model.startEpoch;
  }

  inProgress(nowEpoch) {
    const offset = this.nowOffset(nowEpoch);
    return offset !== null && offset >= 0 && offset <= this.model.spanSec;
  }

  /**
   * Clock times for offsets from `startEpoch`, in the viewer's time zone: `full` names the
   * weekday once the session has run past its first day, `short` is the time alone (beside a
   * T+ offset, which already says how far in), and `tick` is as brief as an axis step allows.
   */
  clockWords(startEpoch) {
    const at = (seconds) => new Date((startEpoch + seconds) * 1000);
    const firstDay = at(0).toDateString();
    return {
      full: (seconds) => (at(seconds).toDateString() === firstDay ? this.timeFormat : this.dayTimeFormat).format(at(seconds)),
      short: (seconds) => this.timeFormat.format(at(seconds)),
      tick: (seconds, step) => (step >= 86400 ? this.dayFormat : step % 3600 === 0 ? this.hourFormat : this.timeFormat).format(at(seconds)),
    };
  }

  when(seconds) {
    return this.clock ? this.clock.full(seconds) : tPlus(seconds);
  }

  // MARK: Sections

  fillHead(nowEpoch) {
    const { t, model } = this;
    const title = model.title === null ? el("h1", "title", t("sharedSession")) : sessionText("h1", "title", model.title, model.lang);

    const meta = el("p", "meta");
    if (model.startEpoch === null) {
      meta.append(el("span", "meta-item", t("relativeTimes")));
    } else {
      const start = new Date(model.startEpoch * 1000);
      meta.append(el("span", "meta-item", t("started", { date: this.dateFormat.format(start), time: this.timeFormat.format(start) })));
    }

    this.progressMark = null;
    this.refreshNote = null;
    if (this.live) {
      const pill = add(el("span", "meta-item live"), el("span", "live-dot"), el("span", "", t("live")));
      const refresh = el("button", "pill-button", t("refresh"));
      refresh.type = "button";
      refresh.addEventListener("click", () => this.actions.refresh());
      this.refreshNote = el("span", "meta-item refresh-note");
      this.refreshNote.setAttribute("role", "status");
      meta.append(pill, refresh, this.refreshNote);
    } else if (model.startEpoch !== null) {
      this.progressMark = add(el("span", "meta-item live"), el("span", "live-dot"), el("span", "", t("inProgress")));
      this.progressMark.hidden = !this.inProgress(nowEpoch);
      meta.append(this.progressMark);
    }

    this.sections.head.replaceChildren(
      title,
      meta,
      ...(model.summary === null ? [] : [sessionText("p", "summary", model.summary, model.lang)]),
    );
  }

  fillWarnings() {
    const { t, model } = this;
    const section = this.sections.warnings;
    section.hidden = model.classWarnings.length === 0;
    if (section.hidden) return section.replaceChildren();
    const list = el("ul", "warnings");
    for (const item of model.classWarnings) {
      const severity = item.severity === null ? null : SEVERITY[item.severity];
      const row = el("li", severity ? severity.className : "warning");
      const head = el("p", "warning-head");
      if (severity) {
        // Three marks, filled up to the level, so the rank reads without its color.
        const pips = el("span", "pips");
        pips.setAttribute("aria-hidden", "true");
        for (let level = 1; level <= 3; level++) pips.append(el("span", level <= severity.level ? "pip pip-on" : "pip"));
        head.append(add(el("span", "severity"), pips, el("span", "", t(severity.word))));
      }
      const pair = [item.a, item.b].filter((name) => name !== null);
      if (pair.length > 0) head.append(sessionText("strong", "warning-pair", pair.join(" + "), model.lang));
      row.append(head);
      if (item.detail !== null) row.append(sessionText("p", "warning-detail", item.detail, model.lang));
      list.append(row);
    }
    section.replaceChildren(el("h2", "", t("classInteractions")), list);
  }

  /**
   * A table whose cells carry their column's name, so a narrow screen can stack them.
   * `numeric` columns (every one after the first) are set flush right, heading included.
   */
  table(className, columns, rows, numeric = false) {
    const table = el("table", className);
    const head = el("tr");
    columns.forEach((column, index) => {
      const cell = el("th", numeric && index > 0 ? "number" : "", column);
      cell.scope = "col";
      head.append(cell);
    });
    const body = el("tbody");
    for (const cells of rows) {
      const row = el("tr");
      cells.forEach((cell, index) => {
        cell.dataset.column = columns[index];
        row.append(cell);
      });
      body.append(row);
    }
    return add(table, add(el("thead"), head), body);
  }

  fillFindings() {
    const { t, model } = this;
    const section = this.sections.findings;
    section.hidden = model.pkFindings.length === 0;
    if (section.hidden) return section.replaceChildren();
    const text = (value) => (value === null ? el("td", "empty", "—") : sessionText("td", "", value, model.lang));
    const rows = model.pkFindings.map((item) => {
      const source = el("td");
      if (item.source === null) {
        source.textContent = "—";
        source.className = "empty";
      } else {
        // The one link on the page: only a URL that parses as https becomes one.
        const href = item.source.url === null ? null : httpsURL(item.source.url);
        if (href === null) {
          source.append(sessionText("span", "", item.source.label, null));
        } else {
          const link = sessionText("a", "source", item.source.label, null);
          link.href = href;
          link.rel = "noopener noreferrer nofollow";
          link.target = "_blank";
          link.referrerPolicy = "no-referrer";
          source.append(link);
        }
      }
      const subject = item.subject === null ? el("th", "empty", "—") : sessionText("th", "", item.subject, model.lang);
      subject.scope = "row";
      return [subject, text(item.with), text(item.mechanism), text(item.effect), source];
    });
    section.replaceChildren(
      el("h2", "", t("pkFindings")),
      this.table("measurements findings", [t("substance"), t("pkWith"), t("pkMechanism"), t("pkEffect"), t("pkSource")], rows),
    );
  }

  fillElimination() {
    const { t, model } = this;
    const section = this.sections.elimination;
    const known = model.eliminations.filter((item) => item.model !== "unknown");
    section.hidden = known.length === 0;
    if (section.hidden) return section.replaceChildren();
    const number = (value) => el("td", value === null ? "number empty" : "number", value ?? "—");
    const rows = known.map((item) => {
      const name = el("th");
      name.scope = "row";
      const label = add(el("span", "readout-label"), paint(el("span", "swatch tint"), item.color), sessionText("span", "readout-text", item.name, model.lang));
      if (item.doseCount > 1) label.append(el("span", "count", `×${item.doseCount}`));
      name.append(label);
      const halfLife = item.model === "zeroOrder" ? t("zeroOrder") : item.halfLifeMin === null ? null : durationText(item.halfLifeMin * 60);
      const at = (seconds) => (seconds === null ? null : this.when(seconds));
      return [
        name,
        number(halfLife),
        number(item.peakAmount === null ? null : amountText(item.peakAmount, item.unit)),
        number(at(item.t50Sec)),
        number(at(item.t90Sec)),
        number(at(item.clearedSec)),
      ];
    });
    section.replaceChildren(
      el("h2", "", t("elimination")),
      this.table("measurements figures", [t("substance"), t("halfLife"), t("peakAmount"), t("gone50"), t("gone90"), t("cleared")], rows, true),
    );
  }

  /** The time at the head of a list row: a button that moves the timeline's cursor there. */
  entryTime(seconds) {
    const offset = tPlus(seconds);
    const canShow = this.model.series.length > 0;
    const node = el(canShow ? "button" : "p", "entry-time");
    node.append(el("span", "entry-offset", offset));
    if (this.clock) node.append(el("span", "entry-clock", this.clock.short(seconds)));
    if (canShow) {
      node.type = "button";
      node.setAttribute("aria-label", this.t("showOnTimeline", { time: this.clock ? `${offset}, ${this.clock.full(seconds)}` : offset }));
      node.addEventListener("click", () => {
        this.timeline.show(seconds);
        this.timeline.chart.scrollIntoView({ block: "nearest", behavior: matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth" });
      });
    }
    return node;
  }

  fillEntries() {
    const { t, model } = this;
    const section = this.sections.entries;
    const all = entries(model);
    section.hidden = all.length === 0;
    if (section.hidden) return section.replaceChildren();
    const list = el("ol", "log");
    for (const entry of all) {
      const row = el("li", entry.kind === "dose" ? "entry entry-dose" : "entry entry-note");
      const body = el("div", "entry-body");
      if (entry.kind === "dose") {
        const dose = entry.dose;
        const amount = dose.amountText ?? (dose.unknown ? t("unknownAmount") : null);
        const title = add(el("p", "entry-title"), sessionText("strong", "entry-name", dose.name, model.lang));
        if (amount !== null) title.append(sessionText("span", "entry-facts", amount, model.lang));
        if (dose.routeText !== null) title.append(sessionText("span", "route-pill", dose.routeText, model.lang));
        body.append(title);
        const notes = [];
        if (dose.endSec !== null) notes.push(t("over", { duration: durationText(dose.endSec - dose.tSec) }));
        if (dose.background) notes.push(t("dailyMedication"));
        if (dose.curve === null) notes.push(t("notModeled"));
        else if (dose.curve.shapeOnly) notes.push(t("timingOnly"));
        if (notes.length > 0) body.append(el("p", "entry-aside", notes.join(" · ")));
        // A dose with no curve is an open mark here and on the timeline.
        row.append(this.entryTime(entry.tSec), paint(el("span", dose.curve === null ? "entry-mark entry-mark-open tint" : "entry-mark tint"), dose.color), body);
      } else {
        const note = entry.note;
        if (note.kind !== "observation") body.append(el("p", "entry-kind", t(note.kind === "checkIn" ? "checkIn" : "summary")));
        if (note.text !== null) body.append(sessionText("p", "note-text", note.text, model.lang));
        const structure = [];
        if (note.shulgin !== null) structure.push(t("shulgin", { rating: SHULGIN_GLYPHS[note.shulgin] }));
        if (note.worked !== null) structure.push(t(WORKED_WORDS[note.worked]));
        if (note.mood !== null) structure.push(t("mood", { value: signed(note.mood) }));
        if (note.energy !== null) structure.push(t("energy", { value: signed(note.energy) }));
        if (note.social !== null) structure.push(t("social", { value: signed(note.social) }));
        if (note.heartRate !== null) structure.push(`♥\uFE0E ${t("heartRate", { value: note.heartRate })}`);
        if (structure.length > 0) {
          const line = el("p", "note-structure");
          for (const part of structure) line.append(el("span", "note-value", part));
          body.append(line);
        }
        for (const group of groupDescriptors(note.descriptors)) {
          const line = el("p", "note-descriptors");
          if (group.domain !== "") line.append(sessionText("span", "descriptor-domain", group.domain, model.lang));
          line.append(sessionText("span", "descriptor-names", group.names.join(" · "), model.lang));
          body.append(line);
        }
        row.append(this.entryTime(entry.tSec), el("span", "entry-mark entry-mark-note"), body);
      }
      list.append(row);
    }
    section.replaceChildren(el("h2", "", t("entries")), list);
  }

  fillActions() {
    const { t, model } = this;
    const options = { locale: this.locale };
    const buttons = [this.copyButton(t("copyMarkdown"), () => sessionMarkdown(model, options))];
    if (model.notes.some((note) => note.kind !== "summary")) {
      buttons.push(this.copyButton(t("copyTripReport"), () => tripReportMarkdown(model, options)));
    }
    this.sections.actions.replaceChildren(...buttons);
  }

  copyButton(label, text) {
    const button = el("button", "button", label);
    button.type = "button";
    let timer = null;
    button.addEventListener("click", async () => {
      const copied = await copyText(text());
      button.textContent = this.t(copied ? "copied" : "copyFailed");
      clearTimeout(timer);
      timer = setTimeout(() => {
        button.textContent = label;
      }, COPIED_FOR_MS);
    });
    button.setAttribute("aria-live", "polite");
    return button;
  }
}

/**
 * Which store's Get Piru link the reader sees: `ios`, `android`, `mac`, or `web` for piruapp.com.
 * An iPad asks for a desktop site and names itself a Mac, so a Mac with a touch screen is an iPad.
 */
export function piruPlatform({ userAgent = "", maxTouchPoints = 0 } = {}) {
  const mac = /Macintosh/.test(userAgent);
  if (/iPhone|iPad|iPod/.test(userAgent) || (mac && maxTouchPoints > 1)) return "ios";
  if (/Android/.test(userAgent)) return "android";
  return mac ? "mac" : "web";
}

/** Puts text on the clipboard, through the old selection command where the new API is refused. */
async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    const area = el("textarea", "offscreen");
    area.value = text;
    area.readOnly = true;
    document.body.append(area);
    area.select();
    let copied = false;
    try {
      copied = document.execCommand("copy");
    } catch {
      copied = false;
    }
    area.remove();
    return copied;
  }
}
