// Keep the compact window independent of the workbench's full-size frame.
const host = window.runtime;
const positionKey = "linyan.orb.anchor";
let anchor, remember, full, drag;
let prior = Promise.resolve();
function storeAnchor() {
  try {
    if (remember && anchor)
      localStorage.setItem(positionKey, JSON.stringify(anchor));
    else localStorage.removeItem(positionKey);
  } catch {
    window.saved("无法记住位置");
  }
}
function clamp(v, min, max) {
  return Math.max(min, Math.min(v, max));
}
function bounds() {
  return {
    x: 0,
    y: 0,
    w: screen.availWidth,
    h: screen.availHeight,
  };
}
function place(point, w, h) {
  const f = bounds(),
    inset = w === 302 ? 135 : 0,
    x = clamp(Math.round(point.x - w / 2), -inset, f.w - w + inset),
    y = clamp(Math.round(point.y - h / 2), -inset, f.h - h + inset);
  host.WindowSetSize(w, h);
  host.WindowSetPosition(x, y);
  window.anchor(point.x - x - w / 2, y + h / 2 - point.y);
}
async function resize(small) {
  const pos = await host.WindowGetPosition();
  if (small) {
    full = { w: innerWidth, h: innerHeight };
    anchor ??= { x: pos.x + innerWidth / 2, y: pos.y + innerHeight / 2 };
    host.WindowSetMinSize(302, 302);
    place(anchor, 302, 302);
    window.anchor(0, 0);
  } else {
    anchor = { x: pos.x + 151, y: pos.y + 151 };
    storeAnchor();
    const f = bounds();
    host.WindowSetMinSize(Math.min(900, f.w), Math.min(620, f.h));
    place(anchor, Math.min(full.w, f.w), Math.min(full.h, f.h));
  }
}
function initialize(state, orb) {
  remember = state.remember;
  host.WindowSetAlwaysOnTop(state.pin);
  const f = bounds();
  host.WindowSetMinSize(Math.min(900, f.w), Math.min(620, f.h));
  if (remember) {
    try {
      const p = JSON.parse(localStorage.getItem(positionKey));
      if (
        p &&
        Number.isFinite(p.x) &&
        Number.isFinite(p.y) &&
        p.x >= f.x &&
        p.y >= f.y &&
        p.x < f.x + f.w &&
        p.y < f.y + f.h
      ) {
        anchor = p;
        place(p, Math.min(innerWidth, f.w), Math.min(innerHeight, f.h));
      }
    } catch {
      storeAnchor();
    }
  }
  orb.addEventListener("pointerdown", (e) => {
    if (e.button !== 0) return;
    orb.setPointerCapture(e.pointerId);
    drag = {
      x: e.screenX,
      y: e.screenY,
      left: e.screenX - e.clientX - (screen.availLeft || 0),
      top: e.screenY - e.clientY - (screen.availTop || 0),
      moved: false,
    };
  });
  orb.addEventListener("pointermove", (e) => {
    if (!drag || !orb.hasPointerCapture(e.pointerId)) return;
    const dx = e.screenX - drag.x,
      dy = e.screenY - drag.y;
    if (!drag.moved && Math.hypot(dx, dy) < 4) return;
    drag.moved = true;
    const f = bounds(),
      inset = innerWidth === 302 ? 135 : 0,
      x = clamp(drag.left + dx, -inset, f.w - innerWidth + inset),
      y = clamp(drag.top + dy, -inset, f.h - innerHeight + inset);
    host.WindowSetPosition(Math.round(x), Math.round(y));
    anchor = { x: x + innerWidth / 2, y: y + innerHeight / 2 };
    window.anchor(0, 0);
  });
  orb.addEventListener("lostpointercapture", () => {
    if (drag?.moved) storeAnchor();
  });
  orb.addEventListener(
    "click",
    (e) => {
      if (e.detail && drag?.moved) e.stopImmediatePropagation();
      drag = null;
    },
    true,
  );
}
export async function fileAction(message) {
  const dialogs = window.go?.main?.DesktopDialogs;
  if (dialogs?.ImportAppearance && dialogs?.ExportAppearance) {
    try {
      if (message === "import") {
        const data = await dialogs.ImportAppearance();
        if (data) window.importPrefs(data);
      } else if (await dialogs.ExportAppearance(message.export))
        window.saved("偏好已导出");
    } catch {
      window.saved("偏好文件操作失败");
    }
    return;
  }
  if (message === "import") {
    const input = document.createElement("input");
    input.type = "file";
    input.accept = ".json";
    input.onchange = async () => {
      const file = input.files[0];
      if (!file || file.size > 65536) return window.saved("无法读取偏好文件");
      try {
        window.importPrefs(await file.text());
      } catch {
        window.saved("无法读取偏好文件");
      }
    };
    input.click();
  } else if (message.export) {
    const link = document.createElement("a");
    link.href = URL.createObjectURL(
      new Blob([message.export], { type: "application/json" }),
    );
    link.download = "灵衍偏好.json";
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  }
}
export const desktop = host?.WindowSetSize
  ? {
      initialize,
      postMessage(message) {
        if (message.save) {
          remember = message.remember;
          storeAnchor();
          host.WindowSetAlwaysOnTop(message.pin);
          try {
            localStorage.setItem("linyan.appearance.v1", message.save);
            window.saved("已保存到本机");
          } catch {
            window.saved("无法保存偏好");
          }
        } else if (message === "center") {
          anchor = null;
          storeAnchor();
          host.WindowCenter();
          window.anchor(0, 0);
        } else if (message === "compact" || message === "expand") {
          prior = prior
            .then(() => resize(message === "compact"))
            .catch(() => window.saved("窗口调整失败"));
        } else fileAction(message);
      },
    }
  : null;
