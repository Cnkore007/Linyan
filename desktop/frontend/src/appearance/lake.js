import {
  Palette,
  ArrowLeft,
  X,
  Search,
  Wind,
  Monitor,
  Keyboard,
  Shield,
  ChevronDown,
} from "lucide-static";
import { desktop, fileAction } from "./desktop.js";
import "./lake.css";
import { adapt, tickDuration } from "./adapt";
import { core } from "./core.js";
export async function setupAppearance() {
  const $ = (s) => document.querySelector(s),
    body = document.body,
    orb = $("#orb"),
    pane = $("#pane"),
    find = $("#find"),
    desk = desktop,
    reduce = matchMedia("(prefers-reduced-motion: reduce)"),
    scheme = matchMedia("(prefers-color-scheme: dark)"),
    engine = createRenderer(),
    icons = {
      type: Palette,
      wind: Wind,
      monitor: Monitor,
      keyboard: Keyboard,
      shield: Shield,
      "chevron-down": ChevronDown,
    };
  $("#return").innerHTML = ArrowLeft + "返回";
  $("#close").innerHTML = X;
  $("#search")?.insertAdjacentHTML("afterbegin", Search);
  const localFonts =
    await window.go?.main?.DesktopDialogs?.FontFamilies?.().catch(() => null);
  const fonts = localFonts || [
    "PingFang SC",
    "Songti SC",
    "Hiragino Sans GB",
    "Helvetica Neue",
    "Microsoft YaHei",
    "Microsoft YaHei Light",
    "Kaiti SC",
    "system-ui",
  ];
  const yahei =
    localFonts && fonts.find((f) => /Microsoft YaHei|微软雅黑/i.test(f));
  const groups = [
    ["外观", "type"],
    ["主题色与动效", "wind"],
    ["窗口", "monitor"],
    ["快捷键", "keyboard"],
    ["本机数据", "shield"],
  ];
  const defaults = {
    color: "auto",
    font: fonts.includes("PingFang SC") ? "PingFang SC" : yahei || "system-ui",
    size: 14,
    weight: 400,
    theme: "light",
    veil: 95,
    speed: 1,
    density: 100,
    follow: true,
    still: false,
    fps: 25,
    pin: true,
    start: true,
    remember: false,
    home: 0,
    esc: true,
    keys: true,
    shortcut: "comma",
    tips: true,
  };
  let state = { ...defaults };
  const fontNames = {
    "PingFang SC": "苹方简体",
    "Songti SC": "宋体",
    "Hiragino Sans GB": "冬青黑体",
    "Microsoft YaHei": "微软雅黑",
  };
  let fontOptions = Object.fromEntries(
    [
      ...new Set(
        [
          yahei,
          "PingFang SC",
          "Songti SC",
          "Hiragino Sans GB",
          ...fonts,
        ].filter((f) => fonts.includes(f)),
      ),
    ].map((f) => [f, fontNames[f] || f]),
  );
  const fields = [
    [
      [
        "font",
        "字体",
        yahei
          ? "使用本机字体，选择细体可呈现 Light 字重。"
          : "可选择本机支持的中文字体。",
        fontOptions,
      ],
      [
        "weight",
        "字重",
        "实际字重取决于字体支持。",
        { 300: "Light · 细体", 400: "Regular · 常规", 500: "Medium · 中等" },
      ],
      ["size", "字号", "", [13, 20, 1, " px"]],
      [
        "theme",
        "明暗模式",
        "选择适合桌面背景的明暗模式。",
        { light: "浅色桌面", dark: "深色桌面", auto: "跟随系统" },
      ],
      ["veil", "背景衬色", "在复杂壁纸上提高文字可读性。", [25, 100, 5, "%"]],
    ],
    [
      ["color", "主题色", "粒子团、文字与背景随选色一起变化。", "palette"],
      ["speed", "流速", "调整粒子的移动速度。", [0.4, 2.4, 0.1, "×"]],
      ["density", "粒子密度", "调整显示的粒子数量。", [35, 100, 1, "%"]],
      ["follow", "指针响应", "鼠标经过时，粒子随指针散开。"],
      ["still", "减少动态", "停用连续运动和展开动画，遵循系统减少动态设置。"],
      [
        "fps",
        "空闲帧率",
        "低电量模式下最高 15 帧。",
        { 15: "15 fps", 25: "25 fps", 40: "40 fps", 60: "60 fps" },
      ],
    ],
    [
      ["pin", "窗口置顶", "让粒子团显示在其他普通窗口上方。"],
      ["start", "启动时展开工作台", "关闭后，启动时仅显示粒子团。"],
      ["remember", "记住窗口位置", "下次启动时恢复上次拖动的位置。"],
      [
        "home",
        "设定首页",
        "选择打开设定时优先显示的页面。",
        Object.fromEntries(groups.map((g, i) => [i, g[0]])),
      ],
      ["center", "窗口位置", "将当前窗口移回可用屏幕中央。", "居中"],
    ],
    [
      [
        "shortcut",
        "展开与收起",
        "仅在本应用获得焦点时生效。",
        { comma: "⌘ ,", slash: "⌘ /", period: "⌘ ." },
      ],
      ["keys", "数字切换分类", "使用 ⌘ 1 至 ⌘ 5 快速切换。"],
      ["esc", "按 Esc 收起", "查找时优先清空查找内容。"],
      ["tips", "显示设定说明", "在选项名称下显示简短说明。"],
      ["search", "查找设定", "按 ⌘ F 查找，回车定位首项。", "开始查找"],
    ],
    [
      ["save", "设定存储", "偏好仅保存在这台设备上。", "立即保存"],
      [
        "export",
        "导出偏好",
        "将当前设定保存为 JSON 文件，不包含账号或凭据。",
        "导出",
      ],
      [
        "import",
        "载入偏好",
        "从本机选择外观与交互偏好，确认后应用。",
        "选择文件",
      ],
      ["reset", "恢复默认", "仅重置外观与交互偏好，保留工作数据。", "恢复默认"],
    ],
  ];
  function valid(obj) {
    const checked = {};
    for (const [key, , , spec] of fields.flat()) {
      if (!(key in defaults) || !Object.hasOwn(obj, key)) continue;
      let v = obj[key];
      if (typeof v !== typeof defaults[key]) continue;
      if (spec === "palette") {
        if (v !== "auto" && !/^#[0-9a-f]{6}$/i.test(v)) continue;
        v = v.toLowerCase();
      } else if (Array.isArray(spec)) {
        if (!Number.isFinite(v) || v < spec[0] || v > spec[1]) continue;
        v = +(spec[0] + Math.round((v - spec[0]) / spec[2]) * spec[2]).toFixed(
          2,
        );
      } else if (spec && !Object.hasOwn(spec, v)) continue;
      checked[key] = v;
    }
    return checked;
  }
  try {
    state = {
      ...state,
      ...valid(
        JSON.parse(localStorage.getItem("linyan.appearance.v1") || "{}"),
      ),
    };
  } catch {}
  let page = state.home,
    opened = false,
    ready = false,
    a = 0,
    from = 0,
    start = -2000,
    visible = true,
    low = false,
    last = 0,
    t = 0,
    clock = 0,
    x = 3,
    y = 3,
    raf,
    timer,
    active = 0,
    scale = 1,
    night = false,
    saveTimer;
  function notice(text) {
    $("#status").textContent = text;
  }
  window.saved = notice;
  function save() {
    clearTimeout(saveTimer);
    let json = JSON.stringify(state);
    if (desk)
      desk.postMessage({
        save: json,
        pin: state.pin,
        remember: state.remember,
      });
    else
      try {
        localStorage.setItem("linyan.appearance.v1", json);
        notice("已保存到本机");
      } catch {
        notice("当前环境无法保存");
      }
  }
  function applyPalette() {
    const css = body.style;
    if (state.color === "auto") {
      for (const key of ["ink", "faint", "accent", "fog", "rule"])
        css.removeProperty("--" + key);
      return;
    }
    const rgb = state.color
      .slice(1)
      .match(/../g)
      .map((v) => parseInt(v, 16) / 255);
    const lo = Math.min(...rgb),
      hi = Math.max(...rgb),
      span = hi - lo;
    const hue = rgb.map((v) => (span ? (v - lo) / span - 0.5 : 0)),
      strength = Math.min(1, span * 3.2);
    function tone(light, chroma) {
      return hue.map((v) => Math.round(255 * (light + chroma * strength * v)));
    }
    const fog = night ? tone(0.105, 0.082) : tone(0.943, 0.077);
    const lum = (c) =>
      c.reduce(
        (sum, v, i) =>
          sum +
          [0.2126, 0.7152, 0.0722][i] * ((v / 255 + 0.055) / 1.055) ** 2.4,
        0,
      );
    function ink(light, chroma, ratio) {
      let c = tone(light, chroma);
      while (
        (night
          ? (lum(c) + 0.05) / (lum(fog) + 0.05)
          : (lum(fog) + 0.05) / (lum(c) + 0.05)) < ratio
      ) {
        c = c.map((v) => (night ? Math.min(255, v + 3) : Math.max(0, v - 3)));
      }
      return c.join(",");
    }
    css.setProperty("--fog", fog.join(","));
    css.setProperty(
      "--ink",
      `rgb(${night ? ink(0.91, 0.14, 9) : ink(0.14, 0.16, 9)})`,
    );
    css.setProperty(
      "--faint",
      `rgb(${night ? ink(0.76, 0.135, 5) : ink(0.33, 0.135, 5)})`,
    );
    const accent = night ? ink(0.76, 0.42, 5) : ink(0.29, 0.48, 5);
    css.setProperty("--accent", `rgb(${accent})`);
    css.setProperty("--rule", `rgba(${accent},.27)`);
  }
  function sync() {
    night =
      state.theme === "dark" || (state.theme === "auto" && scheme.matches);
    body.classList.toggle("night", night);
    body.classList.toggle("still", state.still);
    body.style.setProperty("--font", JSON.stringify(state.font));
    body.style.setProperty("--size", state.size + "px");
    body.style.setProperty("--weight", state.weight);
    body.style.setProperty("--veil", state.veil / 100);
    applyPalette();
    engine.theme(night);
    wake();
  }
  function update(key, v) {
    state[key] = v;
    sync();
    save();
    if (key === "tips") render();
    else layout();
  }
  function layout() {
    const controls = [];
    for (let b of prefs.hidden ? [] : pane.querySelectorAll(".range,.switch")) {
      let type = b.className,
        r = b.getBoundingClientRect(),
        key = b.id;
      let yy = (r.y + r.height / 2 - innerHeight / 2) / scale;
      if (Math.abs(yy) > 261) continue;
      controls.push({
        x: (r.x + r.width / 2 - innerWidth / 2) / scale,
        y: -yy,
        type,
        value:
          type === "range" ? (+b.value - b.min) / (b.max - b.min) : +state[key],
      });
    }
    engine.layout(controls);
    zones();
    wake();
  }
  function el(tag, cls, text) {
    let b = document.createElement(tag);
    if (cls) b.className = cls;
    if (text !== undefined) b.textContent = text;
    return b;
  }
  function makeRow([key, name, desc, spec]) {
    const row = el("div", "row"),
      label = el("div", "label", name),
      control = el("div", "control");
    if (state.tips && desc) label.append(el("small", "", desc));
    row.append(label, control);
    let b;
    if (spec === "palette") {
      const choices = {
        auto: "随桌面",
        "#23675d": "松青",
        "#385784": "黛蓝",
        "#755881": "藤紫",
        "#a24c44": "朱砂",
        "#996c34": "琥珀",
      };
      b = el("input", "custom");
      b.type = "color";
      b.title = "自选颜色";
      function paint() {
        for (let c of control.querySelectorAll("button"))
          c.setAttribute("aria-pressed", state.color === c.dataset.tint);
        b.value = state.color === "auto" ? "#243f40" : state.color;
        b.classList.toggle("chosen", !(state.color in choices));
      }
      for (let [v, title] of Object.entries(choices)) {
        let c = el("button", "swatch", v === "auto" ? title : "");
        c.title = title;
        c.setAttribute("aria-label", title);
        c.dataset.tint = v;
        if (v !== "auto") c.style.background = v;
        c.onclick = () => {
          update(key, v);
          paint();
        };
        control.append(c);
      }
      b.oninput = () => {
        update(key, b.value);
        paint();
      };
      control.append(b);
      paint();
    } else if (Array.isArray(spec)) {
      b = el("input", "range");
      const out = el("output");
      b.type = "range";
      [b.min, b.max, b.step] = spec;
      b.value = state[key];
      out.textContent = state[key] + spec[3];
      b.oninput = () => {
        out.textContent = b.value + spec[3];
        update(key, b.valueAsNumber);
      };
      control.append(b, out);
    } else if (typeof spec === "string") {
      b = el("button", "action", spec);
      b.onclick = () => action(key);
      control.append(b);
    } else if (spec) {
      const pick = el("div", "pick");
      b = el("select");
      for (let [v, txt] of Object.entries(spec)) b.add(new Option(txt, v));
      b.value = state[key];
      b.onchange = () =>
        update(key, typeof defaults[key] === "number" ? +b.value : b.value);
      pick.append(b);
      pick.insertAdjacentHTML("beforeend", icons["chevron-down"]);
      control.append(pick);
    } else {
      b = el("button", "switch");
      b.setAttribute("role", "switch");
      b.setAttribute("aria-checked", state[key]);
      b.onclick = () => {
        update(key, !state[key]);
        b.setAttribute("aria-checked", state[key]);
      };
      control.append(b);
    }
    b.setAttribute("aria-label", name);
    b.id = key;
    return row;
  }
  function go(i, id) {
    page = i;
    find.value = "";
    render();
    if (id) {
      let b = $("#" + id);
      b.focus({ preventScroll: true });
      b.scrollIntoView({ block: "nearest" });
    }
  }
  for (let [i, [name, icon]] of groups.entries()) {
    let b = el("button");
    b.innerHTML = icons[icon] + name;
    b.onclick = () => go(i);
    $("#preferences nav").append(b);
  }
  function render() {
    let text = find.value.trim().toLowerCase();
    pane.replaceChildren();
    pane.scrollTop = 0;
    pane.dataset.page = page;
    $("#name").textContent = text ? "查找结果" : groups[page][0];
    [...$("#preferences nav").children].forEach((b, i) =>
      b.setAttribute("aria-current", !text && i === page),
    );
    if (text) {
      for (let [i, list] of fields.entries())
        for (let [id, name, desc] of list)
          if ((name + desc + groups[i][0] + id).toLowerCase().includes(text)) {
            let b = el("button", "action", groups[i][0] + "　/　" + name);
            b.onclick = () => go(i, id);
            pane.append(b);
          }
      if (!pane.children.length) pane.append(el("div", "", "没有匹配的设定"));
    } else {
      for (let field of fields[page]) pane.append(makeRow(field));
      if (!page) {
        let sample = el("div", "sample", "山静水流，万物自得。");
        sample.append(el("span", "", "Linyan   0123456789"));
        pane.append(sample);
      }
    }
    layout();
  }
  function confirmChange(text, callback) {
    $("#confirm")?.remove();
    let bar = el("div", "", text);
    bar.id = "confirm";
    let yes = el("button", "", "确认"),
      no = el("button", "", "取消");
    yes.onclick = () => {
      callback();
      sync();
      save();
      render();
    };
    no.onclick = () => bar.remove();
    bar.append(yes, no);
    pane.append(bar);
    bar.scrollIntoView({ block: "nearest" });
  }
  window.importPrefs = (json) => {
    try {
      const o = JSON.parse(json);
      if (o.version !== 1 || !o.prefs || !Object.keys(valid(o.prefs)).length)
        throw Error();
      go(4);
      confirmChange("应用文件中的有效设定？", () => {
        state = { ...state, ...valid(o.prefs) };
      });
    } catch {
      notice("无法识别偏好文件");
    }
  };
  function action(key) {
    if (key === "save") save();
    if (key === "reset")
      confirmChange("恢复默认外观与交互设定？", () => {
        state = { ...defaults };
        desk?.postMessage("center");
      });
    if (key === "search") find.focus();
    if (key === "center") desk?.postMessage(key);
    if (key === "import") fileAction(key);
    if (key === "export")
      fileAction({
        export: JSON.stringify({ version: 1, prefs: state }, null, 2),
      });
  }
  find.oninput = render;
  find.onkeydown = (e) => {
    if (e.key === "Enter" && !e.isComposing && find.value.trim()) {
      e.preventDefault();
      pane.querySelector("button")?.click();
    }
  };
  pane.onscroll = layout;
  const prefs = $("#preferences"),
    root = $("#root");
  function createRenderer() {
    try {
      return core($("canvas"), false);
    } catch {
      body.classList.add("no-gpu");
      return { theme() {}, layout() {}, draw() {} };
    }
  }
  function settings(show) {
    if (show) window.dispatchEvent(new Event("linyan:voice-inactive"));
    prefs.hidden = !show;
    root.hidden = show;
    layout();
    if (show) $("#return").focus();
    else $("#appearance")?.focus();
  }
  $("#return").onclick = () => settings(false);
  window.addEventListener("linyan:appearance", () => settings(true));
  window.addEventListener("linyan:collapse", () => {
    if (opened) toggle();
  });
  window.addEventListener("linyan:expand", () => {
    if (!prefs.hidden) settings(false);
    if (!opened) toggle();
  });
  function zones() {
    let d = 302 - 72 * a,
      left = 726 - 436 * a - d / 2,
      top = 450 - 235 * a - d / 2;
    Object.assign(orb.style, {
      left: left + "px",
      top: top + "px",
      width: d + "px",
      height: d + "px",
    });
  }
  function setReady(v) {
    ready = v;
    prefs.inert = root.inert = !v;
    body.classList.toggle("ready", v);
    window.dispatchEvent(new Event(v ? "linyan:ready" : "linyan:voice-inactive"));
    zones();
  }
  let compact = false,
    offset = [0, 0];
  window.anchor = (x, y) => {
    offset = [x, y];
    resize();
  };
  let adapting = true,
    formation = 0,
    writing = false,
    stage = 0,
    gathered = false,
    currentLabel = "",
    changed = 0;
  function toggle() {
    if (adapting) return;
    opened = !opened;
    if (opened && compact) {
      compact = false;
      desk.postMessage("expand");
    }
    start = performance.now();
    from = a;
    body.classList.toggle("open", opened);
    setReady(false);
    x = y = 3;
    wake();
  }
  orb.onclick = $("#close").onclick = toggle;
  addEventListener("keydown", (e) => {
    if (e.isComposing) return;
    if (e.metaKey) {
      if (e.key === { comma: ",", period: ".", slash: "/" }[state.shortcut]) {
        e.preventDefault();
        toggle();
        return;
      }
      if (!prefs.hidden && ready && e.key === "f") {
        e.preventDefault();
        find.focus();
        find.select();
      }
      if (!prefs.hidden && ready && state.keys && /^[1-5]$/.test(e.key)) {
        e.preventDefault();
        go(+e.key - 1);
      }
      return;
    }
    if (e.key === "Escape" && opened) {
      if (!prefs.hidden && find.value) {
        find.value = "";
        render();
      } else if (state.esc) toggle();
    }
  });
  function clearPointer() {
    if (x === 3 && y === 3) return;
    x = y = 3;
    wake();
  }
  orb.addEventListener("pointermove", (event) => {
    if (
      adapting ||
      reduce.matches ||
      state.still ||
      !state.follow ||
      event.buttons ||
      a !== +opened
    )
      return clearPointer();
    const bounds = orb.getBoundingClientRect();
    const dx = event.clientX - bounds.left - bounds.width / 2;
    const dy = bounds.top + bounds.height / 2 - event.clientY;
    // The click target includes the surrounding ring. Only the inner globe reacts.
    const unit = (opened ? 104 : 146) * scale;
    if (Math.hypot(dx, dy) > unit * 0.7) return clearPointer();
    x = dx / unit;
    y = dy / unit;
    wake();
  });
  for (const name of [
    "pointerleave",
    "pointercancel",
    "pointerdown",
    "lostpointercapture",
  ])
    orb.addEventListener(name, clearPointer);
  window.addEventListener("blur", clearPointer);
  window.nativeVisibility = (v, l) => {
    if (!v) {
      clearPointer();
      window.dispatchEvent(new Event("linyan:voice-inactive"));
    }
    visible = v;
    low = l;
    wake();
  };
  function wake() {
    clearTimeout(timer);
    cancelAnimationFrame(raf);
    active = performance.now();
    raf = requestAnimationFrame(draw);
  }
  function draw() {
    if (!visible || document.hidden) {
      last = 0;
      return;
    }
    const now = performance.now(),
      dt = last ? Math.min(0.1, (now - last) / 1000) : 0;
    last = now;
    const still = reduce.matches || state.still,
      k = still ? 1 : Math.min(1, (now - start) / (opened ? 1150 : 850));
    if (!still) {
      clock += dt;
      t += dt * state.speed;
    }
    let next =
      k === 1 ? +opened : from + (+opened - from) * k * k * (3 - 2 * k);
    if (a !== next) {
      a = next;
      zones();
    }
    if (opened && a >= 0.94 && !ready) setReady(true);
    if (!adapting && desk && !opened && !a && !compact) {
      compact = true;
      offset = [0, 0];
      desk.postMessage("compact");
    }
    formation = still
      ? +writing
      : Math.max(0, Math.min(1, formation + ((writing ? 1 : -1) * dt) / 0.95));
    const elapsed = Math.max(0, now - changed);
    // Align the end of each flight with the visible digit, including 100%.
    const settle = 105;
    const change = still || gathered ? 1 : Math.min(1, elapsed / settle);
    const tick = still
      ? 0
      : Math.min(1, elapsed / tickDuration) - settle / tickDuration;
    const progress =
      stage === 0
        ? 0.18 * (still ? 1 : Math.min(1, elapsed / 1900))
        : stage === 1
          ? 1 - ((1 - change) * 0.0082 * settle) / tickDuration
          : 0.18 + 0.82 * (stage + 0.01 * tick);
    engine.draw({
      progress,
      formation,
      gather: gathered ? (still ? 1 : Math.min(1, elapsed / 1450)) : 0,
      change,
      shift: adapting ? [0, 0] : offset.map((v) => v / scale),
      tint:
        state.color === "auto"
          ? [-1, 0, 0]
          : state.color
              .slice(1)
              .match(/../g)
              .map((v) => parseInt(v, 16) / 255),
      t,
      clock,
      mouse: state.follow ? [x, y] : [3, 3],
      opening: a,
      rate: (state.speed - 0.4) / 2,
      density: state.density / 100,
      follow: +(state.follow && !still && !adapting && x !== 3),
    });
    if (still) return;
    const hz = low
      ? 15
      : k < 1 ||
          (adapting && (progress < 1 || elapsed < 1450 || !writing)) ||
          now - active < 550
        ? 60
        : state.fps;
    const schedule = () => (raf = requestAnimationFrame(draw));
    if (hz === 60) schedule();
    else timer = setTimeout(schedule, 1000 / hz - 6);
  }
  function resize() {
    clearPointer();
    scale =
      desk && innerWidth === 302 && innerHeight === 302
        ? 1
        : Math.min(1, innerWidth / 1452, innerHeight / 900);
    body.style.setProperty("--scale", scale);
    layout();
  }
  reduce.addEventListener("change", wake);
  scheme.addEventListener("change", sync);
  document.addEventListener("visibilitychange", wake);
  addEventListener("resize", resize);
  desk?.initialize(state, orb);
  sync();
  render();
  resize();
  const panel = $("#adapt");
  async function runDetection(manual) {
    adapting = orb.inert = true;
    const first =
      panel &&
      (await adapt(
        panel,
        (value, label, gather = false) => {
          if (label && (!writing || value !== stage))
            engine.inscription?.(Math.round(value * 100), !writing);
          if (label && (!writing || value !== stage || gather !== gathered)) {
            stage = value;
            gathered = gather;
            changed = performance.now();
          }
          panel.classList.toggle("leaving", !label);
          if (
            label &&
            label !== currentLabel &&
            !reduce.matches &&
            !state.still
          ) {
            panel
              .querySelector("header")
              .animate([{ opacity: 0 }, { opacity: 1 }], {
                duration: 640,
                easing: "ease-out",
              });
          }
          currentLabel = label;
          writing = Boolean(label);
          wake();
        },
        (cpus) => {
          resize();
          if (body.classList.contains("no-gpu")) return;
          if (reduce.matches || state.still) return;
          if (cpus <= 4) {
            try {
              if (!localStorage.getItem("linyan.appearance.v1")) {
                state.fps = 15;
                state.density = 65;
                save();
                render();
              }
            } catch {
              /* Keep current settings. */
            }
          }
        },
        manual,
      ));
    if (panel) panel.hidden = true;
    adapting = orb.inert = false;
    formation = 0;
    writing = false;
    if (first || state.start || !desk) toggle();
    else wake();
  }
  window.addEventListener("linyan:detect", async () => {
    if (adapting || !opened || !ready) return;
    toggle();
    adapting = orb.inert = true;
    if (!reduce.matches && !state.still)
      await new Promise((resolve) => setTimeout(resolve, 880));
    await runDetection(true);
  });
  adapting = orb.inert = false;
  if (state.start || !desk) toggle();
  else wake();
}
