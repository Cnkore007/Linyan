// Cache individual masks so an increment moves only the digits that change.
const masks = new Map();
function stroke(char) {
  if (masks.has(char)) return masks.get(char);
  const mask = document.createElement("canvas");
  mask.width = 240;
  mask.height = 360;
  const ctx = mask.getContext("2d");
  ctx.scale(3, 3);
  ctx.textAlign = "center";
  ctx.font =
    char === "%"
      ? '400 42px "Helvetica Neue", system-ui, sans-serif'
      : '300 112px "Helvetica Neue", system-ui, sans-serif';
  ctx.fillText(char, 40, char === "%" ? 59 : 104);
  const { data } = ctx.getImageData(0, 0, mask.width, mask.height);
  const ink = [];
  for (let i = 3; i < data.length; i += 4) if (data[i] > 90) ink.push(i >> 2);
  const pixels = Uint32Array.from(ink);
  masks.set(char, pixels);
  return pixels;
}
export function glyphs(percent, count) {
  const digits = String(percent);
  const shapes = [...digits, "%"].map(stroke);
  return Array.from({ length: count }, (_, i) => {
    const symbol = i % 8 === 0;
    const index = symbol
      ? digits.length
      : (i - 1 - Math.floor(i / 8)) % digits.length;
    const shape = shapes[index];
    const pixel = shape[Math.floor(((i * 0.61803398875) % 1) * shape.length)];
    const center =
      174 +
      (symbol
        ? digits.length * 32
        : (index - (digits.length - 1) / 2) * 64 - 24);
    return [center + (pixel % 240) / 3 - 40, 110 - Math.floor(pixel / 240) / 3];
  });
}
