import { useMemo, type ReactNode } from "react";
import { VirtualList } from "./VirtualList";

export interface LargeTextPreviewProps {
  text: string;
  emptyText?: string;
  ariaLabel?: string;
  virtualizeThreshold?: number;
  height?: number;
  lineHeight?: number;
  overscan?: number;
  isDiff?: boolean;
  renderText?: (text: string) => ReactNode;
}

function formatByteSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

function detectUnifiedDiff(lines: string[]): boolean {
  for (let i = 0; i < Math.min(lines.length, 200); i += 1) {
    const line = lines[i];
    if (
      line.startsWith("@@ ") ||
      line.startsWith("diff --git ") ||
      line.startsWith("+++ ") ||
      line.startsWith("--- ")
    ) {
      return true;
    }
  }
  return false;
}

function diffLineClass(line: string, diffMode: boolean): string {
  if (!diffMode) return "text-preview-line";
  if (line.startsWith("@@ ") || line.startsWith("diff --git ")) {
    return "text-preview-line hunk";
  }
  if (line.startsWith("+") && !line.startsWith("+++ ")) {
    return "text-preview-line add";
  }
  if (line.startsWith("-") && !line.startsWith("--- ")) {
    return "text-preview-line del";
  }
  return "text-preview-line";
}

/**
 * Virtualized monospace preview for large artifacts, logs, and unified diffs.
 * Short texts keep the calm plain `.pre-box` surface; long texts switch to windowing.
 */
export function LargeTextPreview({
  text,
  emptyText = "暂无内容",
  ariaLabel = "文本预览",
  virtualizeThreshold = 80,
  height = 360,
  lineHeight = 22,
  overscan = 10,
  isDiff,
  renderText,
}: LargeTextPreviewProps) {
  const { lines, byteCount, diffMode } = useMemo(() => {
    if (!text) {
      return { lines: [] as string[], byteCount: 0, diffMode: false };
    }
    const split = text.split("\n");
    const bytes = new TextEncoder().encode(text).byteLength;
    return {
      lines: split,
      byteCount: bytes,
      diffMode: isDiff ?? detectUnifiedDiff(split),
    };
  }, [isDiff, text]);

  if (lines.length === 0) {
    return <div className="pre-box muted">{emptyText}</div>;
  }

  const isVirtualized = lines.length > virtualizeThreshold;
  const lineNoWidth = `${Math.max(2, String(lines.length).length)}ch`;

  if (!isVirtualized) {
    return (
      <div className="stack" style={{ gap: 6 }}>
        <div className="pre-box" role="region" aria-label={ariaLabel}>
          {diffMode ? (
            lines.map((line, idx) => (
              <div key={idx} className={diffLineClass(line, true)}>
                <span className="text-preview-ln" style={{ width: lineNoWidth }}>
                  {idx + 1}
                </span>
                <span className="text-preview-code">{renderText ? renderText(line || " ") : line || " "}</span>
              </div>
            ))
          ) : (
            renderText ? renderText(text) : text
          )}
        </div>
      </div>
    );
  }

  return (
    <div className="stack" style={{ gap: 8 }}>
      <div className="row" style={{ gap: 8 }}>
        <span className="muted" style={{ fontSize: 12 }}>
          共 {lines.length} 行 · {formatByteSize(byteCount)}
        </span>
        <div className="row-left" style={{ gap: 6 }}>
          {diffMode && <span className="chip warn">差异高亮</span>}
          <span className="chip">虚拟窗口预览</span>
        </div>
      </div>
      <VirtualList
        items={lines}
        itemHeight={lineHeight}
        height={height}
        overscan={overscan}
        ariaLabel={ariaLabel}
        className="text-preview-virtual"
        getItemKey={(_line, index) => index}
        renderItem={(line, index) => (
          <div className={diffLineClass(line, diffMode)} style={{ height: lineHeight, lineHeight: `${lineHeight}px` }}>
            <span className="text-preview-ln" style={{ width: lineNoWidth }}>
              {index + 1}
            </span>
            <span className="text-preview-code" title={line}>
              {line || " "}
            </span>
          </div>
        )}
      />
    </div>
  );
}
