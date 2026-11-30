const channel = "atoms-probe";
const send = data => parent.postMessage({ ch: channel, ...data }, "*");
const pause = ms => new Promise(resolve => setTimeout(resolve, ms));
let firstError = null;
let errorCount = 0;
let warningCount = 0;
let lastMutation = performance.now();

const observer = new MutationObserver(() => { lastMutation = performance.now(); });
observer.observe(document, { subtree: true, childList: true, attributes: true, characterData: true });

const extensionSource = /^(?:chrome-extension|moz-extension|safari(?:-web)?-extension):[/]{2}/i;
const stackFrame = /^(?:\s*at\s+(?:.*\(|(?:async )?)|(?:[^@:]*@)?)(\S+?):(\d+):(\d+)\)?[ \t]*$/i;
const previewDocSource = /^(?:https?:\/\/[^/]+)?\/api\/projects\/[^/]+\/versions\/\d+\/doc$/;

function stackLocation(error, filterInjected = false) {
  if (typeof error?.stack !== "string") return [0, 0];
  let hasLocatedFrame = false;
  let namedLocation;
  for (const frame of error.stack.split(/\r?\n/)) {
    const match = stackFrame.exec(frame);
    if (!match) continue;
    const [, source, line, col] = match;
    hasLocatedFrame = true;
    if (extensionSource.test(source) || source === "<anonymous>") continue;
    if (filterInjected) namedLocation ??= [+line, +col];
    const path = source.split(/[?#]/, 1)[0];
    if (path === "about:srcdoc") return [+line, +col, path];
    if (/(?:^|\/)app\.js$/.test(path)) return [+line, +col, "app.js"];
    // Inline document offsets use the same mapping as window.onerror.
    if (previewDocSource.test(path)) return [+line, +col];
  }
  // Extension frames are explicit, and injected inline scripts can have an
  // entirely anonymous stack despite a document URL in window.onerror.
  return namedLocation ?? (filterInjected && hasLocatedFrame ? null : [0, 0]);
}

function recordError(kind, msg, line = 0, col = 0, source) {
  const error = { kind, msg: String(msg), line, col, ...(source && { source }) };
  errorCount++;
  firstError ??= error;
  if (errorCount <= 20) send({ t: "error", e: error });
}

window.onerror = (msg, source, line, col, error) => {
  if (extensionSource.test(source || "") || stackLocation(error, true) === null) return;
  recordError("error", msg, line, col);
};
window.addEventListener("unhandledrejection", event => {
  const error = event.reason;
  const coordinates = stackLocation(error, true);
  if (coordinates) recordError("rejection", error?.message ?? error, ...coordinates);
});
// React's dev diagnostics use a "Warning:" prefix in older versions and may
// use unprefixed format strings in React 19.
const reactWarningPatterns = [
  /^Each child in a list should have a unique ["']key["'] prop/,
  /^Encountered two children with the same key/,
  /^React does not recognize the .* prop on a DOM element/,
  /^A component is changing (?:an uncontrolled|a controlled) input/,
  /^You provided a `(?:value|checked)` prop to a form field without an `onChange` handler/,
  /^Cannot update a component .* while rendering a different component/,
  /^In HTML, .* cannot be a (?:child|descendant) of [\s\S]*This will cause a hydration error\./,
  /^validateDOMNesting\(\.\.\.\):/
];
const reactFrame = /\b(?:react-dom|react[_-]jsx)(?=[-./_:]|\b)/i;
function reactWarning(args) {
  const [first] = args;
  if (typeof first !== "string" || args.some(arg => arg instanceof Error)) return false;
  const message = first.replace(/^Warning:\s+/, "");
  const prefixed = message !== first;
  if (reactWarningPatterns.some(pattern => pattern.test(message))) return true;
  if (prefixed && args.slice(1).some(arg => typeof arg === "string" && /\n\s+at\s/.test(arg) && reactFrame.test(arg))) return true;
  if (!prefixed && !(args.length > 1 && /%[sdifoOc]/.test(first))) return false;
  // Skip reactWarning and the console wrapper. Later frames can be React
  // event dispatchers calling unrelated application code.
  return reactFrame.test(new Error().stack?.split(/\n/)[3] || "");
}

function recordWarning(msg) {
  warningCount++;
  if (warningCount <= 20) send({ t: "warning", e: { kind: "warning", msg: String(msg), line: 0, col: 0 } });
}

const consoleError = console.error.bind(console);
console.error = (...args) => {
  const msg = args.map(arg => String(arg)).join(" ");
  if (reactWarning(args)) recordWarning(msg);
  else recordError("console", msg, ...stackLocation(args.find(arg => arg instanceof Error)));
  consoleError(...args);
};

const roles = {
  button: "button,input[type=button],input[type=submit],[role=button]",
  textbox: "input:not([type]),input:is([type=text],[type=search],[type=email],[type=tel],[type=url],[type=password]),textarea,[contenteditable=true]",
  number: "input[type=number]",
  date: "input:is([type=date],[type=datetime-local],[type=time])",
  select: "select",
  checkbox: "input:is([type=checkbox],[type=radio])",
  link: "a[href]",
  any: "*"
};
const compact = text => String(text ?? "").trim().replace(/\s+/g, " ");
const fold = text => compact(text).toLowerCase();
const textOf = el => compact(el?.innerText);
// Untargeted text checks exclude transient toast notifications.
function pageText() {
  const hidden = document.body ? [...document.body.querySelectorAll("[data-atoms-toast]")] : [];
  if (!hidden.length) return textOf(document.body);
  if (observer.takeRecords().length) lastMutation = performance.now();
  const saved = hidden.map(el => el.getAttribute("style"));
  for (const el of hidden) el.style.setProperty("display", "none", "important");
  try {
    return textOf(document.body);
  } finally {
    hidden.forEach((el, i) => saved[i] === null ? el.removeAttribute("style") : el.setAttribute("style", saved[i]));
    observer.takeRecords();
  }
}
const bodyText = () => document.body && getComputedStyle(document.body).display !== "none" ? textOf(document.body) : "";
const chars = () => [...bodyText().replace(/\s/g, "")].length;
const excerpt = () => [...bodyText()].slice(0, 600).join("");
const contains = (actual, expected) => [expected].flat().some(text => fold(actual).includes(fold(text)));

function visible(el) {
  const r = el.getBoundingClientRect();
  return r.width > 0 && r.height > 0 && getComputedStyle(el).visibility !== "hidden";
}

function locate(target, testidMode) {
  if (!target) return document.body ? [document.body] : [];
  if (testidMode) {
    if (typeof target.testid !== "string" || Object.keys(target).some(key => !["testid", "nth"].includes(key))) {
      throw new Error("规划师定位器只接受 testid 和 nth");
    }
    return nth([...document.querySelectorAll("[data-testid]")].filter(el => el.dataset.testid === target.testid && visible(el)), target);
  }
  if (Object.hasOwn(target, "testid")) throw new Error("金标定位器不能使用 testid");
  if (target.any_of) {
    if (Object.keys(target).length !== 1) throw new Error("any_of 必须独立使用");
    for (const alternative of target.any_of) {
      const list = locate(alternative, false);
      if (list.length) return list;
    }
    return [];
  }
  const role = target.role ?? "any";
  const selector = roles[role];
  if (!selector) throw new Error("未知 role");
  const controls = target.label === undefined ? null : new Set(
    [...document.querySelectorAll("label")].filter(label => contains(label.innerText, target.label)).map(label => label.control)
  );
  const textMatches = el => {
    if (target.text === undefined) return true;
    const values = [el.innerText];
    if (role === "button" || role === "link") values.push(el.value, el.getAttribute("aria-label"), el.title);
    return values.some(value => contains(value, target.text));
  };
  const matches = [...document.querySelectorAll(selector)].filter(el =>
    visible(el) && textMatches(el) &&
    (target.placeholder === undefined || contains(el.getAttribute("placeholder"), target.placeholder)) &&
    (!controls || controls.has(el))
  );
  const deepest = role === "any" && target.text !== undefined ?
    matches.filter(el => ![...el.querySelectorAll("*")].some(child => visible(child) && textMatches(child))) :
    matches;
  return nth(deepest, target);
}

function nth(list, target) {
  return target.nth === undefined ? list : list.slice(target.nth, target.nth + 1);
}

async function find(target, testidMode, timeout) {
  const started = performance.now();
  let matches = locate(target, testidMode);
  while (matches.length === 0 && performance.now() - started < timeout) {
    await pause(Math.min(50, Math.max(0, timeout - (performance.now() - started))));
    matches = locate(target, testidMode);
  }
  return matches;
}

function event(el, type) {
  el.dispatchEvent(new Event(type, { bubbles: true }));
}

function fill(el, value) {
  const proto = [HTMLInputElement, HTMLTextAreaElement, HTMLSelectElement].find(type => el instanceof type);
  if (proto) Object.getOwnPropertyDescriptor(proto.prototype, "value").set.call(el, value);
  else if (el.isContentEditable) el.textContent = value;
  else throw new Error("目标无法填写");
  event(el, "input");
  event(el, "change");
}

function select(el, value) {
  const options = [...(el.options || [])];
  const choice = options.find(option => option.value === value || option.text === value) ||
    options.find(option => contains(option.value, value) || contains(option.text, value));
  if (!choice) throw new Error("找不到选项 " + value);
  el.selectedIndex = choice.index;
  event(el, "change");
}

function enter(el) {
  const keyEvent = type => new KeyboardEvent(type, { key: "Enter", code: "Enter", bubbles: true, cancelable: true });
  const submit = el.dispatchEvent(keyEvent("keydown"));
  el.dispatchEvent(keyEvent("keypress"));
  el.dispatchEvent(keyEvent("keyup"));
  const form = el.form || el.closest("form");
  if (submit && form) HTMLFormElement.prototype.requestSubmit.call(form);
}

const pass = value => ({ ok: true, value });
const fail = reason => ({ ok: false, reason, excerpt: excerpt() });

async function stepResult(step, testidMode, locateMS) {
  switch (step.op) {
    case "wait": await pause(step.ms); return pass();
    case "expect_no_error": return errorCount ? fail("运行时报错：" + firstError.msg + " @L" + firstError.line) : pass();
    case "expect_visible_text_min": return chars() >= step.chars ? pass() : fail("可见文字少于 " + step.chars + " 字");
    case "reload": return fail("reload 必须由外层执行");
  }
  const noWait = step.op === "expect_not_exists";
  const matches = await find(step.target, testidMode, noWait ? 0 : locateMS);
  const el = matches[0];
  switch (step.op) {
    case "expect_not_exists": return el ? fail("元素仍然存在") : pass();
    case "snapshot_count":
    case "expect_count_delta": return pass(matches.length);
    case "expect_count": return matches.length === step.eq ? pass() : fail("预期 " + step.eq + " 个，实际 " + matches.length + " 个");
  }
  if (!el) return fail("找不到元素 " + JSON.stringify(step.target));
  switch (step.op) {
    case "fill": fill(el, step.value); return pass();
    case "select": select(el, step.value); return pass();
    case "check": if (!el.checked) el.click(); return pass();
    case "click": el.scrollIntoView({ block: "nearest", inline: "nearest" }); el.click(); return pass();
    case "press_enter": enter(el); return pass();
    case "expect_exists": return pass();
  }
  const text = step.target ? textOf(el) : pageText();
  switch (step.op) {
    case "snapshot_text":
    case "expect_text_changed": return pass(text);
    case "expect_text": return contains(text, step.value) ? pass() : fail("文字不包含 " + JSON.stringify(step.value));
    case "expect_no_text": return contains(text, step.value) ? fail("仍包含文字 " + JSON.stringify(step.value)) : pass();
    default: return fail("未知操作 " + step.op);
  }
}

async function settle(max, quiet) {
  const started = performance.now();
  while (performance.now() - started < max) {
    if (window.__atomsPending === 0 && performance.now() - Math.max(started, lastMutation) >= quiet) break;
    await pause(Math.min(25, Math.max(0, max - (performance.now() - started))));
  }
  return Math.round(performance.now() - started);
}

function selectorFor(el) {
  const selector = el.dataset?.testid ? `[data-testid=${CSS.escape(el.dataset.testid)}]` :
    el.id ? "#" + CSS.escape(el.id) : CSS.escape(el.localName) + [...el.classList].slice(0, 2).map(c => "." + CSS.escape(c)).join("");
  const parent = el.parentElement;
  if (!parent || document.querySelectorAll(selector).length === 1) return selector;
  return selectorFor(parent) + " > :nth-child(" + ([...parent.children].indexOf(el) + 1) + ")";
}

function lintIssue(el, rule, severity, message) {
  const { x, y, width: w, height: h } = el.getBoundingClientRect();
  return { rule, severity, message, selector: selectorFor(el), rect: { x, y, w, h } };
}

function lintVisible(el) {
  return visible(el) && el.checkVisibility({ opacityProperty: true, visibilityProperty: true });
}

function crushed(el, text, style) {
  const length = [...text].length;
  if (el.childElementCount || length > 12) return false;
  const range = document.createRange();
  range.selectNodeContents(el);
  const vertical = style.writingMode !== "horizontal-tb";
  const lines = new Set([...range.getClientRects()].filter(r => r.width && r.height)
    .map(r => Math.round(vertical ? r.x : r.y))).size;
  return lines >= 2 && ((/\p{Script=Han}|\p{Script=Hiragana}|\p{Script=Katakana}|\p{Script=Hangul}/u.test(text) &&
    length / lines <= 2) || el.getBoundingClientRect().width < 2 * parseFloat(style.fontSize));
}

function colorReader() {
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = 1;
  const ctx = canvas.getContext("2d", { colorSpace: "srgb", willReadFrequently: true });
  const cache = new Map();
  return css => {
    if (!cache.has(css)) {
      ctx.clearRect(0, 0, 1, 1);
      ctx.fillStyle = css;
      ctx.fillRect(0, 0, 1, 1);
      cache.set(css, Array.from(ctx.getImageData(0, 0, 1, 1).data, n => n / 255));
    }
    return cache.get(css);
  };
}

function over([r, g, b, a], [R, G, B, A]) {
  const alpha = a + A * (1 - a);
  const mix = (top, bottom) => alpha ? (top * a + bottom * A * (1 - a)) / alpha : 0;
  return [mix(r, R), mix(g, G), mix(b, B), alpha];
}

function overVisualMedia(el) {
  const r = el.getBoundingClientRect();
  const cx = r.left + r.width / 2, cy = r.top + r.height / 2;
  if (cx < 0 || cy < 0 || cx >= innerWidth || cy >= innerHeight) return false;
  for (const hit of document.elementsFromPoint(cx, cy)) {
    if (hit === el || el.contains(hit) || hit.contains(el)) continue;
    if (hit.matches("canvas,video,img,svg")) return true;
  }
  return false;
}

function contrast(el, style, color) {
  let bg = [0, 0, 0, 0];
  for (let node = el; node && bg[3] < 1; node = node.parentElement) {
    const paint = node === el ? style : getComputedStyle(node);
    if (paint.backgroundImage !== "none") return;
    bg = over(bg, color(paint.backgroundColor));
  }
  // HUD text layered over a sibling <canvas>/<video>/<img>/<svg> cannot be scored against a white fallback.
  if (bg[3] < 0.85 && overVisualMedia(el)) return;
  bg = over(bg, [1, 1, 1, 1]);
  const light = rgb => rgb.slice(0, 3).reduce((sum, n, i) =>
    sum + [0.2126, 0.7152, 0.0722][i] * (n <= 0.04045 ? n / 12.92 : ((n + 0.055) / 1.055) ** 2.4), 0);
  const fg = light(over(color(style.color), bg)), back = light(bg);
  return (Math.max(fg, back) + 0.05) / (Math.min(fg, back) + 0.05);
}

function layoutLint(ids, mobile) {
  const issues = [];
  const add = (...args) => issues.push(lintIssue(...args));
  const declared = new Set(ids);
  const root = document.scrollingElement;
  const overflow = root.scrollWidth - innerWidth;
  const color = colorReader();
  const right = new Set();
  const parents = new Set();
  for (const el of document.querySelectorAll("body *")) {
    if (el.matches("script,style,template,link,meta")) continue;
    const shown = lintVisible(el);
    const r = el.getBoundingClientRect();
    if (declared.has(el.getAttribute("data-testid"))) {
      const x = r.x + scrollX, y = r.y + scrollY;
      const cx = r.x + r.width / 2, cy = r.y + r.height / 2;
      let reachableByScroll = false, clippedByScroll = false;
      for (let parent = el.parentElement; parent && parent !== root; parent = parent.parentElement) {
        if (!/^(auto|scroll)$/.test(getComputedStyle(parent).overflowY) || parent.scrollHeight <= parent.clientHeight) continue;
        const top = parent.getBoundingClientRect().top + parent.clientTop;
        const offset = r.top - top + parent.scrollTop;
        if (offset + r.height > 0 && offset < parent.scrollHeight) {
          reachableByScroll = true;
          if (cy < top || cy >= top + parent.clientHeight) clippedByScroll = true;
        }
      }
      const hit = cx >= 0 && cx < innerWidth && cy >= 0 && cy < innerHeight && !clippedByScroll &&
        !el.disabled && !el.matches(":disabled") && getComputedStyle(el).pointerEvents !== "none";
      const outsideY = !reachableByScroll && (y + r.height <= 0 || y >= root.scrollHeight);
      if (!shown || x + r.width <= 0 || x >= root.scrollWidth || outsideY ||
          (hit && !el.contains(document.elementFromPoint(cx, cy)))) {
        add(el, "L4", "error", "静态 testid 不可见、超出文档或被遮挡");
      }
    }
    if (el.matches("img") && el.complete && el.naturalWidth === 0) add(el, "L5", "warn", "图片加载失败");
    if (!shown) continue;
    if (mobile && el.matches("button,a,input,select") && (r.width < 24 || r.height < 24)) {
      add(el, "L6", "warn", "移动端点击目标小于 24×24px");
    }
    if (overflow > 1 && r.right > innerWidth + 1) {
      let parent = el.parentElement;
      while (parent && !/^(auto|scroll)$/.test(getComputedStyle(parent).overflowX)) parent = parent.parentElement;
      if (!parent || parent === root) {
        right.add(el);
        for (let node = el.parentElement; node && !parents.has(node); node = node.parentElement) parents.add(node);
      }
    }
    if (!(el instanceof HTMLElement) || (r.width <= 1 && r.height <= 1)) continue;
    const text = compact(el.matches("input:is([type=button],[type=submit],[type=reset])") ? el.value :
      [...el.childNodes].filter(n => n.nodeType === Node.TEXT_NODE).map(n => n.data).join(""));
    if (!text) continue;
    const style = getComputedStyle(el);
    if (crushed(el, text, style)) add(el, "L2", "error", "短文字被挤压成多行");
    const ratio = contrast(el, style, color);
    const size = parseFloat(style.fontSize);
    const large = size >= 24 || (size >= 18 && Number(style.fontWeight) >= 700);
    if (ratio < 1.5) add(el, "L3", "error", "文字与背景几乎同色不可见");
    else if (ratio < (large ? 3 : 4.5)) add(el, "L3", "warn", "文字对比度不足 (" + ratio.toFixed(2) + ")");
  }
  for (const el of right) {
    if (!parents.has(el)) {
      const severity = mobile && overflow > 8 && !el.matches("canvas") ? "error" : "warn";
      add(el, "L1", severity, "页面横向溢出 " + overflow + "px");
    }
  }
  return issues;
}

let dbReplies = 0;
const openDialog = () => document.querySelector(":modal,:popover-open,dialog[open]");
async function headerLint(ms) {
  const issues = [];
  const deadline = performance.now() + ms;
  for (const el of document.querySelectorAll(":is(header,[role=banner]) :is(button,[role=button],input[type=button],input[type=submit])")) {
    if (performance.now() + 150 > deadline) break;
    if (!el.isConnected || !lintVisible(el) || el.matches(":disabled,[aria-disabled=true]")) continue;
    const started = performance.now(), replies = dbReplies, hash = location.hash, dialog = openDialog();
    const issue = lintIssue(el, "L7", "warn", "页眉按钮没有触发页面变化或数据操作");
    el.click();
    await pause(150);
    if (lastMutation < started && dbReplies === replies && !window.__atomsPending && location.hash === hash && openDialog() === dialog) issues.push(issue);
  }
  return issues;
}

window.addEventListener("message", async event => {
  if (event.source !== parent) return;
  if (event.data?.ch === "atoms-db") dbReplies++;
  if (event.data?.ch !== channel) return;
  const msg = event.data;
  switch (msg.t) {
    case "step": {
      let result;
      try { result = await stepResult(msg.step, msg.testidMode, msg.locate_ms ?? 1000); }
      catch (error) { result = fail(error.message); }
      send({ t: "step_result", sid: msg.sid, ...result });
      break;
    }
    case "settle":
      send({ t: "settled", sid: msg.sid, ms: await settle(msg.max_ms, msg.quiet_ms), error_count: errorCount, excerpt: excerpt() });
      break;
    case "lint": {
      try {
        const issues = msg.actions ? await headerLint(msg.ms) : layoutLint(msg.static_testids, msg.mobile);
        send({ t: "lint_result", sid: msg.sid, issues });
      } catch (error) {
        send({ t: "lint_result", sid: msg.sid, error: error.message });
      }
      break;
    }
    case "baseline": {
      const visibleChars = chars();
      const visibleContent = [...document.querySelectorAll("body *")].some(el =>
        !el.matches("script,style,template,link,meta") && visible(el));
      const elements = [...document.querySelectorAll("[data-testid]")];
      const missing = msg.static_testids.filter(id => !elements.some(el => el.getAttribute("data-testid") === id));
      send({
        t: "baseline_result", sid: msg.sid,
        blank: visibleChars < 10 && !visibleContent, visible_chars: visibleChars, missing_testids: missing,
        error_count: errorCount
      });
      break;
    }
  }
});

send({ t: "boot" });
