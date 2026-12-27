import { useCallback, useMemo, useRef, useState } from "react";
import type { KeyboardEvent, ReactNode, UIEvent } from "react";

export interface VirtualListProps<T> {
  items: readonly T[];
  itemHeight: number;
  height: number;
  overscan?: number;
  getItemKey: (item: T, index: number) => string | number;
  renderItem: (item: T, index: number) => ReactNode;
  ariaLabel: string;
  emptyState?: ReactNode;
  className?: string;
  role?: "list" | "listbox" | "region";
  itemRole?: "listitem" | "option";
}

/**
 * Zero-dependency fixed-height virtualized list with overscan and keyboard scrolling.
 * Bounds mounted DOM nodes to keep memory usage steady on 8GB-RAM devices.
 */
export function VirtualList<T>({
  items,
  itemHeight,
  height,
  overscan = 4,
  getItemKey,
  renderItem,
  ariaLabel,
  emptyState,
  className,
  role = "list",
  itemRole = "listitem",
}: VirtualListProps<T>) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const [scrollTop, setScrollTop] = useState(0);

  const safeItemHeight = Math.max(1, itemHeight);
  const safeHeight = Math.max(1, height);
  const safeOverscan = Math.max(0, Math.floor(overscan));
  const totalHeight = items.length * safeItemHeight;
  const maxScrollTop = Math.max(0, totalHeight - safeHeight);
  const effectiveScrollTop = Math.min(Math.max(0, scrollTop), maxScrollTop);

  const { startIndex, endIndex } = useMemo(() => {
    if (items.length === 0) {
      return { startIndex: 0, endIndex: 0 };
    }
    const visibleStart = Math.floor(effectiveScrollTop / safeItemHeight);
    const visibleCount = Math.ceil(safeHeight / safeItemHeight);
    const start = Math.max(0, visibleStart - safeOverscan);
    const end = Math.min(items.length, visibleStart + visibleCount + safeOverscan);
    return { startIndex: start, endIndex: end };
  }, [effectiveScrollTop, items.length, safeHeight, safeItemHeight, safeOverscan]);

  const handleScroll = useCallback((e: UIEvent<HTMLDivElement>) => {
    setScrollTop(Math.max(0, e.currentTarget.scrollTop));
  }, []);

  const handleKeyDown = useCallback(
    (e: KeyboardEvent<HTMLDivElement>) => {
      if (items.length === 0) return;
      let next: number | null = null;
      const pageStep = Math.max(safeItemHeight, safeHeight - safeItemHeight);

      switch (e.key) {
        case "ArrowDown":
          next = effectiveScrollTop + safeItemHeight;
          break;
        case "ArrowUp":
          next = effectiveScrollTop - safeItemHeight;
          break;
        case "PageDown":
          next = effectiveScrollTop + pageStep;
          break;
        case "PageUp":
          next = effectiveScrollTop - pageStep;
          break;
        case "Home":
          next = 0;
          break;
        case "End":
          next = maxScrollTop;
          break;
        default:
          return;
      }

      e.preventDefault();
      const clamped = Math.min(Math.max(0, next), maxScrollTop);
      if (containerRef.current) {
        containerRef.current.scrollTop = clamped;
      }
      setScrollTop(clamped);
    },
    [effectiveScrollTop, items.length, maxScrollTop, safeHeight, safeItemHeight]
  );

  if (items.length === 0) {
    return <>{emptyState ?? <div className="empty-state">暂无记录</div>}</>;
  }

  const visibleItems = items.slice(startIndex, endIndex);
  const offsetY = startIndex * safeItemHeight;
  const effectiveItemRole = role === "listbox" ? "option" : itemRole;

  return (
    <div
      ref={containerRef}
      className={className ? `virtual-list ${className}` : "virtual-list"}
      style={{ height: safeHeight, overflowY: "auto" }}
      role={role}
      aria-label={ariaLabel}
      tabIndex={0}
      onScroll={handleScroll}
      onKeyDown={handleKeyDown}
    >
      <div className="virtual-list-spacer" style={{ height: totalHeight, position: "relative" }}>
        <div
          className="virtual-list-window"
          style={{
            position: "absolute",
            top: 0,
            left: 0,
            right: 0,
            transform: `translateY(${offsetY}px)`,
          }}
        >
          {visibleItems.map((item, offset) => {
            const index = startIndex + offset;
            return (
              <div
                key={getItemKey(item, index)}
                className="virtual-list-item"
                role={role === "region" ? undefined : effectiveItemRole}
                aria-setsize={role === "region" ? undefined : items.length}
                aria-posinset={role === "region" ? undefined : index + 1}
                style={{ height: safeItemHeight }}
              >
                {renderItem(item, index)}
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}
