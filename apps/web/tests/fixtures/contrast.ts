export async function renderedContrast({
  gradientEndpoint,
  selector,
  property = "color",
  pseudo,
  text,
}: {
  gradientEndpoint?: 0 | 1;
  selector: string;
  property?: "color" | "borderTopColor";
  pseudo?: "::placeholder";
  text?: string;
}) {
  const node = Array.from(document.querySelectorAll(selector)).find(
    (element) => text === undefined || element.textContent?.trim() === text,
  );

  if (!node) throw new Error(`Missing contrast target: ${selector} ${text ?? ""}`);

  // Flush pending styles before waiting for the control's color transition.
  node.getBoundingClientRect();
  await Promise.all(node.getAnimations().map((animation) => animation.finished));

  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = 1;
  const context = canvas.getContext("2d", { colorSpace: "srgb" })!;
  const backgrounds: string[] = [];

  for (let layer = property === "color" ? node : node.parentElement; layer; layer = layer.parentElement) {
    backgrounds.unshift(getComputedStyle(layer).backgroundColor);
  }

  const paint = (color: string) => {
    context.fillStyle = color;
    context.fillRect(0, 0, 1, 1);
  };

  const luminance = () => {
    const [red, green, blue] = Array.from(context.getImageData(0, 0, 1, 1).data, (channel) => {
      const value = channel / 255;

      return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
    });

    return 0.2126 * red! + 0.7152 * green! + 0.0722 * blue!;
  };

  paint(getComputedStyle(document.documentElement).colorScheme === "dark" ? "black" : "white");
  backgrounds.forEach(paint);
  const style = getComputedStyle(node, pseudo);

  if (gradientEndpoint !== undefined) {
    const stops = [...style.backgroundImage.matchAll(/([\w-]+\([^()]*\))\s+(?:0|100)%/g)];
    const color = stops[gradientEndpoint]?.[1];

    if (style.backgroundImage !== "none" && !color) {
      throw new Error(`Missing gradient endpoint: ${style.backgroundImage}`);
    }

    if (color) paint(color);
  }

  const background = luminance();
  context.globalAlpha = pseudo ? Number(style.opacity) : 1;
  paint(style[property]);
  const foreground = luminance();

  return (Math.max(foreground, background) + 0.05) / (Math.min(foreground, background) + 0.05);
}
