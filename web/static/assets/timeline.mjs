// The timeline card: the app's stacked curves on one axis, a cursor that can be dragged,
// hovered or moved with the keyboard, and a table that reads every substance at the cursor.

import { amountText, durationText, peakMoment, substanceAt, substanceNames, tPlus, valueAt } from "./core.mjs";
import { add, el, paint, sessionText, svg } from "./dom.mjs";
import { phaseGlyph } from "./glyphs.mjs";

const PLOT = { padX: 12, top: 22, axis: 26, rowGap: 24, labelHeight: 20 };
const TICK_STEPS = [300, 600, 900, 1800, 3600, 7200, 10800, 14400, 21600, 43200, 86400, 172800, 604800, 2592000];
const KEY_STEPS = [60, 300, 600, 900, 1800, 3600, 7200, 21600, 86400];
const PHASE_WORDS = {
  onset: "phaseOnset", comeup: "phaseComeup", peak: "phasePeak", offset: "phaseOffset",
  afterglow: "phaseAfterglow", ended: "phaseEnded", before: "phaseBefore",
};
const READ_ALOUD_LIMIT = 6;

const clamp = (value, min, max) => Math.min(Math.max(value, min), max);
const round1 = (value) => Math.round(value * 10) / 10;

export class Timeline {
  /** @param t  the page's translator */
  constructor(t) {
    this.t = t;
    this.model = null;
    this.clock = null;
    this.layout = "combined";
    this.cursorSec = 0;
    this.nowSec = null;
    this.following = false;
    // Whether the cursor still stands where the page put it, at the top of the tallest curve.
    this.atPeak = false;
    this.dragging = false;
    this.width = 0;

    this.element = el("section", "card timeline");
    this.time = el("p", "scrub-time");
    this.timeOffset = el("strong", "scrub-offset");
    this.timeClock = el("span", "scrub-clock");
    // Without a Now to follow the cursor starts at the peak, so its offset is said to be the
    // peak's and is never read as the time elapsed.
    this.timeNote = el("span", "scrub-note", t("sessionPeak"));
    this.time.append(this.timeOffset, this.timeClock, this.timeNote);

    this.layoutSwitch = el("div", "segmented");
    this.layoutSwitch.setAttribute("role", "group");
    this.layoutSwitch.setAttribute("aria-label", t("layout"));
    this.layoutButtons = {
      combined: el("button", "segment", t("layoutCombined")),
      rows: el("button", "segment", t("layoutBySubstance")),
    };
    for (const [layout, button] of Object.entries(this.layoutButtons)) {
      button.type = "button";
      button.addEventListener("click", () => this.setLayout(layout));
      this.layoutSwitch.append(button);
    }

    this.chart = el("div", "chart");
    this.chart.tabIndex = 0;
    this.chart.setAttribute("role", "slider");
    this.chart.setAttribute("aria-label", t("slider"));
    this.chart.setAttribute("aria-orientation", "horizontal");
    this.chart.setAttribute("aria-valuemin", "0");
    this.svg = svg("svg", { class: "plot", "aria-hidden": "true", focusable: "false" });
    this.labels = el("div", "row-labels");
    this.chart.append(this.svg, this.labels);

    this.table = el("table", "readout");
    const head = el("tr");
    add(head, el("th", "readout-name", t("substance")), el("th", "readout-number", t("intensity")), el("th", "readout-phase", t("phase")), el("th", "readout-number readout-amount", t("inBody")));
    for (const cell of head.children) cell.scope = "col";
    this.tableBody = el("tbody");
    add(this.table, add(el("thead"), head), this.tableBody);


    add(this.element, add(el("div", "timeline-head"), this.time, this.layoutSwitch), this.chart, this.table);

    this.chart.addEventListener("pointerdown", (event) => this.pointerDown(event));
    this.chart.addEventListener("pointermove", (event) => this.pointerMove(event));
    this.chart.addEventListener("pointerup", (event) => this.pointerEnd(event));
    this.chart.addEventListener("pointercancel", (event) => this.pointerEnd(event));
    this.chart.addEventListener("keydown", (event) => this.keyDown(event));

    if (typeof ResizeObserver === "function") {
      new ResizeObserver(() => {
        if (this.model && Math.abs(this.chart.clientWidth - this.width) >= 1) this.draw();
      }).observe(this.chart);
    }
  }

  /**
   * Shows a session. A later call replaces the curves and keeps the cursor, layout and focus.
   * `clock` gives clock times for offsets (`full`, `tick`), or is `null` in a relative session;
   * `nowSec` is the present as seconds from the session's start, or `null`.
   */
  setModel(model, clock, nowSec) {
    const first = this.model === null;
    this.model = model;
    this.clock = clock;
    this.names = substanceNames(model);
    this.rowNames = [...new Set(model.series.map((item) => item.name))];
    this.element.hidden = this.names.length === 0;
    this.layoutSwitch.hidden = this.rowNames.length < 2;
    if (this.rowNames.length < 2) this.layout = "combined";
    this.chart.hidden = model.series.length === 0;
    // A curve that shows timing only has a height that says nothing, so it gets no percentage.
    this.timingOnly = new Set(model.doses.filter((item) => item.curve !== null && item.curve.shapeOnly).map((item) => item.name));
    this.chart.setAttribute("aria-valuemax", String(model.spanSec));
    this.keyStep = KEY_STEPS.find((step) => model.spanSec / step <= 150) ?? KEY_STEPS[KEY_STEPS.length - 1];

    this.nowSec = this.visibleNow(nowSec);
    if (first) {
      this.following = this.nowSec !== null;
      this.cursorSec = this.following ? this.nowSec : peakMoment(model);
      this.atPeak = !this.following;
    } else if (this.following && this.nowSec !== null) {
      this.cursorSec = this.nowSec;
    } else if (this.atPeak) {
      this.cursorSec = peakMoment(model);
    } else {
      this.following = false;
      this.cursorSec = clamp(this.cursorSec, 0, model.spanSec);
    }
    this.buildTable();
    this.draw();
  }

  /** Moves the Now line. `nowSec` is seconds from the session's start, or `null` when it has none. */
  setNow(nowSec) {
    if (!this.model) return;
    this.nowSec = this.visibleNow(nowSec);
    if (this.nowSec === null) this.following = false;
    else if (this.following && !this.dragging) this.cursorSec = this.nowSec;
    this.place();
  }

  /** Puts the cursor at a moment the person chose. */
  show(seconds) {
    if (!this.model) return;
    this.following = false;
    this.atPeak = false;
    this.cursorSec = clamp(Math.round(seconds), 0, this.model.spanSec);
    this.place();
  }

  visibleNow(nowSec) {
    return nowSec !== null && nowSec >= 0 && nowSec <= this.model.spanSec ? nowSec : null;
  }

  setLayout(layout) {
    if (this.layout === layout) return;
    this.layout = layout;
    this.draw();
  }

  // MARK: Input

  secondsAt(event) {
    const box = this.svg.getBoundingClientRect();
    const fraction = (event.clientX - box.left - PLOT.padX) / Math.max(box.width - 2 * PLOT.padX, 1);
    return clamp(fraction, 0, 1) * this.model.spanSec;
  }

  pointerDown(event) {
    if (event.pointerType === "mouse" && event.button !== 0) return;
    this.dragging = true;
    this.chart.setPointerCapture?.(event.pointerId);
    this.show(this.secondsAt(event));
  }

  pointerMove(event) {
    if (this.dragging || event.pointerType === "mouse") this.show(this.secondsAt(event));
  }

  pointerEnd(event) {
    this.dragging = false;
    if (this.chart.hasPointerCapture?.(event.pointerId)) this.chart.releasePointerCapture(event.pointerId);
  }

  keyDown(event) {
    if (event.altKey || event.ctrlKey || event.metaKey) return;
    const step = this.keyStep * (event.shiftKey ? 10 : 1);
    const snapped = Math.round(this.cursorSec / this.keyStep) * this.keyStep;
    let next;
    switch (event.key) {
      case "ArrowLeft": case "ArrowDown": next = snapped - step; break;
      case "ArrowRight": case "ArrowUp": next = snapped + step; break;
      case "PageDown": next = snapped - this.keyStep * 10; break;
      case "PageUp": next = snapped + this.keyStep * 10; break;
      case "Home": next = 0; break;
      case "End": next = this.model.spanSec; break;
      default: return;
    }
    event.preventDefault();
    this.show(next);
  }

  // MARK: Table

  buildTable() {
    this.rows = this.names.map((name) => {
      const row = el("tr");
      const first = this.model.series.find((item) => item.name === name) ?? this.model.eliminations.find((item) => item.name === name);
      const nameCell = el("th", "readout-name");
      nameCell.scope = "row";
      const label = el("span", "readout-label");
      add(label, paint(el("span", "swatch tint"), first.color), sessionText("span", "readout-text", name, this.model.lang));
      if (first.doseCount > 1) label.append(el("span", "count", `×${first.doseCount}`));
      nameCell.append(label);
      const intensity = el("td", "readout-number");
      const phase = el("td", "readout-phase");
      const amount = el("td", "readout-number readout-amount");
      add(row, nameCell, intensity, phase, amount);
      return { name, intensity, phase, amount, phaseKey: undefined };
    });
    this.tableBody.replaceChildren(...this.rows.map((row) => row.intensity.parentNode));
  }

  // MARK: Drawing

  ticks(plotWidth) {
    const span = this.model.spanSec;
    const most = clamp(Math.floor(plotWidth / 76), 2, 8);
    const step = TICK_STEPS.find((candidate) => span / candidate <= most) ?? Math.ceil(span / most / 2592000) * 2592000;
    // In a clock session the marks sit on round clock times, in the viewer's own time zone.
    let first = 0;
    if (this.model.startEpoch !== null) {
      const local = this.model.startEpoch - new Date(this.model.startEpoch * 1000).getTimezoneOffset() * 60;
      first = (step - (local % step)) % step;
    }
    const out = [];
    for (let seconds = first; seconds <= span; seconds += step) {
      out.push({ seconds, label: this.clock ? this.clock.tick(seconds, step) : seconds === 0 ? "T+0" : durationText(seconds) });
    }
    return out;
  }

  draw() {
    const model = this.model;
    if (model.series.length === 0) {
      this.place();
      return;
    }
    const width = Math.max(this.chart.clientWidth, 240);
    this.width = width;
    const plotWidth = width - 2 * PLOT.padX;
    const rows = this.layout === "rows" ? this.rowNames : [null];
    const rowHeight = this.layout === "rows" ? 54 : width < 480 ? 150 : 190;
    const labelHeight = this.layout === "rows" ? PLOT.labelHeight : 0;
    const band = rowHeight + labelHeight + PLOT.rowGap;
    const bottom = PLOT.top + rows.length * band - PLOT.rowGap;
    const height = bottom + PLOT.axis;
    const x = (seconds) => PLOT.padX + (seconds / model.spanSec) * plotWidth;
    this.x = x;

    this.svg.setAttribute("viewBox", `0 0 ${width} ${height}`);
    this.svg.setAttribute("width", width);
    this.svg.setAttribute("height", height);
    this.svg.replaceChildren();
    this.labels.replaceChildren();
    this.dots = [];
    this.pressed();

    // Time marks first, so every curve draws over them.
    const ticks = svg("g", { class: "ticks" });
    for (const tick of this.ticks(plotWidth)) {
      const at = round1(x(tick.seconds));
      ticks.append(svg("line", { x1: at, x2: at, y1: PLOT.top, y2: bottom + 4, class: "tick" }));
      const anchor = at < 28 ? "start" : at > width - 28 ? "end" : "middle";
      const text = svg("text", { x: anchor === "start" ? PLOT.padX : anchor === "end" ? width - PLOT.padX : at, y: bottom + 19, "text-anchor": anchor, class: "tick-label" });
      text.textContent = tick.label;
      ticks.append(text);
    }
    this.svg.append(ticks);

    rows.forEach((name, index) => {
      const top = PLOT.top + index * band + labelHeight;
      const base = top + rowHeight;
      const y = (value) => base - (value / 255) * rowHeight;
      this.svg.append(svg("line", { x1: PLOT.padX, x2: width - PLOT.padX, y1: base, y2: base, class: "baseline" }));

      if (name !== null) {
        // The name sits on its own curve's highest point, so it reads as that row's and not the one above.
        const peak = Math.max(...model.series.filter((item) => item.name === name).map((item) => Math.max(...item.samples)));
        const label = sessionText("span", "row-label", name, model.lang);
        label.style.setProperty("top", `${round1(y(peak) - labelHeight - 2)}px`);
        this.labels.append(label);
      }

      for (const item of model.series) {
        if (name !== null && item.name !== name) continue;
        const start = x(item.startSec);
        const end = x(item.startSec + item.durSec);
        const steps = clamp(Math.ceil((end - start) / 2), 2, 480);
        let line = "";
        for (let i = 0; i <= steps; i++) {
          const seconds = item.startSec + (i / steps) * item.durSec;
          line += `${i === 0 ? "M" : "L"}${round1(x(seconds))} ${round1(y(valueAt(item, seconds) ?? 0))}`;
        }
        const group = paint(svg("g", { class: "series tint" }), item.color);
        group.append(svg("path", { d: `${line}L${round1(end)} ${base}L${round1(start)} ${base}Z`, class: "series-area" }));
        group.append(svg("path", { d: line, class: "series-line" }));
        this.svg.append(group);
        const dot = paint(svg("circle", { r: 4.5, class: "cursor-dot tint" }), item.color);
        this.dots.push({ item, dot, y });
      }

      // Each dose is a mark on the baseline of its substance's row.
      for (const dose of model.doses) {
        // A dose with no curve has no row of its own; on the shared axis it is an open mark.
        if (name !== null && dose.name !== name) continue;
        const modeled = this.rowNames.includes(dose.name);
        this.svg.append(paint(svg("circle", { cx: round1(x(dose.tSec)), cy: base, r: 4, class: modeled ? "dose-mark tint" : "dose-mark dose-mark-open tint" }), dose.color));
      }
    });

    this.nowLine = svg("g", { class: "now" });
    const nowLabel = svg("text", { y: 10, class: "now-label" });
    nowLabel.textContent = this.t("now");
    this.nowLine.append(svg("line", { y1: PLOT.top, y2: bottom, class: "now-rule" }), nowLabel);
    this.cursor = svg("line", { y1: PLOT.top - 4, y2: bottom + 4, class: "cursor" });
    this.svg.append(this.nowLine, this.cursor, ...this.dots.map((entry) => entry.dot));
    this.place();
  }

  pressed() {
    for (const [layout, button] of Object.entries(this.layoutButtons)) button.setAttribute("aria-pressed", String(layout === this.layout));
  }

  /** Puts the cursor, the Now line and every reading at their current moments. */
  place() {
    const model = this.model;
    const seconds = this.cursorSec;
    this.timeOffset.textContent = tPlus(seconds);
    this.timeClock.textContent = this.clock ? this.clock.full(seconds) : "";
    this.timeClock.hidden = this.clock === null;
    this.timeNote.hidden = !this.atPeak;

    if (model.series.length > 0) {
      const at = round1(this.x(seconds));
      this.cursor.setAttribute("x1", at);
      this.cursor.setAttribute("x2", at);
      for (const { item, dot, y } of this.dots) {
        const value = valueAt(item, seconds);
        if (value === null) {
          dot.setAttribute("visibility", "hidden");
        } else {
          dot.setAttribute("visibility", "visible");
          dot.setAttribute("cx", at);
          dot.setAttribute("cy", round1(y(value)));
        }
      }
      if (this.nowSec === null) {
        this.nowLine.setAttribute("visibility", "hidden");
      } else {
        const nowAt = round1(this.x(this.nowSec));
        this.nowLine.setAttribute("visibility", "visible");
        const [rule, label] = this.nowLine.children;
        rule.setAttribute("x1", nowAt);
        rule.setAttribute("x2", nowAt);
        const anchor = nowAt < 28 ? "start" : nowAt > this.width - 28 ? "end" : "middle";
        label.setAttribute("x", nowAt);
        label.setAttribute("text-anchor", anchor);
      }
    }

    const spoken = [];
    for (const row of this.rows) {
      const state = substanceAt(model, row.name, seconds);
      const timingOnly = state.intensity !== null && this.timingOnly.has(row.name);
      const measured = state.intensity !== null && !timingOnly;
      const intensity = measured ? `${Math.round(state.intensity * 100)}%` : timingOnly ? this.t("intensityTimingOnly") : "—";
      row.intensity.textContent = intensity;
      row.intensity.classList.toggle("empty", timingOnly);
      const amount = state.amount === null ? "—" : amountText(state.amount.value, state.amount.unit);
      row.amount.textContent = amount;

      const glyphKind = state.phase === "ended" ? (state.sleep ? "sleep" : "ended") : state.phase;
      const key = `${state.phase}/${glyphKind}`;
      if (key !== row.phaseKey) {
        row.phaseKey = key;
        row.phase.className = state.phase === null ? "readout-phase" : `readout-phase phase-${state.phase}`;
        if (state.phase === null) row.phase.replaceChildren("—");
        else row.phase.replaceChildren(...[phaseGlyph(glyphKind), el("span", "", this.t(PHASE_WORDS[state.phase]))].filter(Boolean));
      }

      if (spoken.length < READ_ALOUD_LIMIT) {
        const parts = [];
        if (measured || timingOnly) parts.push(intensity);
        if (state.phase !== null) parts.push(this.t(PHASE_WORDS[state.phase]));
        if (state.amount !== null) parts.push(this.t("amountInBody", { amount }));
        spoken.push(`${row.name}: ${parts.length > 0 ? parts.join(", ") : this.t("noEffect")}`);
      }
    }
    if (this.rows.length > READ_ALOUD_LIMIT) spoken.push(this.t("andMore", { count: this.rows.length - READ_ALOUD_LIMIT }));
    const when = [tPlus(seconds), ...(this.clock ? [this.clock.full(seconds)] : []), ...(this.atPeak ? [this.t("sessionPeak")] : [])].join(", ");
    this.chart.setAttribute("aria-valuenow", String(Math.round(seconds)));
    this.chart.setAttribute("aria-valuetext", [when, ...spoken].join(". "));
  }
}
