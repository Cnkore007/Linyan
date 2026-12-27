import { describe, expect, it } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { VirtualList } from "../components/VirtualList";
import { LargeTextPreview } from "../components/LargeTextPreview";
import { MemoryView } from "../components/MemoryView";
import type { MemoryNode } from "../types/linyan";

describe("VirtualList", () => {
  const items = Array.from({ length: 500 }, (_, i) => ({
    id: `row-${i}`,
    label: `第 ${i + 1} 条记录`,
  }));

  it("renders only the visible window plus overscan with accurate aria attributes", () => {
    render(
      <VirtualList
        items={items}
        itemHeight={40}
        height={240}
        overscan={2}
        ariaLabel="测试虚拟列表"
        getItemKey={(item) => item.id}
        renderItem={(item) => <span>{item.label}</span>}
      />
    );

    const list = screen.getByRole("list", { name: "测试虚拟列表" });
    expect(list).toBeInTheDocument();
    expect(list).toHaveAttribute("tabindex", "0");

    const rendered = screen.getAllByRole("listitem");
    // height 240 / itemHeight 40 = 6 visible + overscan 2 below = 8 mounted rows
    expect(rendered.length).toBe(8);
    expect(rendered[0]).toHaveAttribute("aria-setsize", "500");
    expect(rendered[0]).toHaveAttribute("aria-posinset", "1");
    expect(screen.getByText("第 1 条记录")).toBeInTheDocument();
    expect(screen.queryByText("第 500 条记录")).not.toBeInTheDocument();
  });

  it("updates the visible window when scrolled and via keyboard navigation", () => {
    render(
      <VirtualList
        items={items}
        itemHeight={40}
        height={240}
        overscan={2}
        ariaLabel="滚动测试列表"
        getItemKey={(item) => item.id}
        renderItem={(item) => <span>{item.label}</span>}
      />
    );

    const list = screen.getByRole("list", { name: "滚动测试列表" });
    fireEvent.scroll(list, { target: { scrollTop: 4000 } });
    // scrollTop 4000 / 40 = index 100
    expect(screen.getByText("第 101 条记录")).toBeInTheDocument();
    expect(screen.queryByText("第 1 条记录")).not.toBeInTheDocument();

    fireEvent.keyDown(list, { key: "End" });
    expect(screen.getByText("第 500 条记录")).toBeInTheDocument();

    fireEvent.keyDown(list, { key: "Home" });
    expect(screen.getByText("第 1 条记录")).toBeInTheDocument();

    fireEvent.keyDown(list, { key: "PageDown" });
    expect(list.scrollTop).toBe(200);

    fireEvent.keyDown(list, { key: "ArrowDown" });
    expect(list.scrollTop).toBe(240);

    fireEvent.keyDown(list, { key: "ArrowUp" });
    expect(list.scrollTop).toBe(200);
  });

  it("renders empty state when items list is empty", () => {
    render(
      <VirtualList
        items={[]}
        itemHeight={40}
        height={200}
        ariaLabel="空列表"
        getItemKey={(_item, idx) => idx}
        renderItem={() => null}
        emptyState={<div>没有可显示的数据</div>}
      />
    );

    expect(screen.getByText("没有可显示的数据")).toBeInTheDocument();
    expect(screen.queryByRole("list")).not.toBeInTheDocument();
  });
});

describe("LargeTextPreview", () => {
  it("renders empty text cleanly", () => {
    render(<LargeTextPreview text="" emptyText="暂无产物" />);
    expect(screen.getByText("暂无产物")).toBeInTheDocument();
  });

  it("keeps plain pre-box for short text and virtualizes long diff artifacts", () => {
    const short = "第一行\n第二行";
    const { rerender } = render(<LargeTextPreview text={short} ariaLabel="产物预览" />);
    expect(screen.queryByText("虚拟窗口预览")).not.toBeInTheDocument();
    expect(screen.getByText(/第一行/)).toBeInTheDocument();

    const longDiffLines = [
      "diff --git a/demo.txt b/demo.txt",
      "@@ -1,200 +1,200 @@",
      ...Array.from({ length: 200 }, (_, i) => (i % 2 === 0 ? `+新增行 ${i + 1}` : `-删除行 ${i + 1}`)),
    ];
    rerender(<LargeTextPreview text={longDiffLines.join("\n")} ariaLabel="大产物差异" />);

    expect(screen.getByText(/共 202 行/)).toBeInTheDocument();
    expect(screen.getByText("差异高亮")).toBeInTheDocument();
    expect(screen.getByText("虚拟窗口预览")).toBeInTheDocument();

    const rows = screen.getAllByRole("listitem");
    expect(rows.length).toBeLessThan(60);
  });
});

describe("MemoryView virtualization integration", () => {
  it("switches to VirtualList when memory nodes exceed 50 items", () => {
    const nodes: MemoryNode[] = Array.from({ length: 80 }, (_, i) => ({
      id: `mem-${i}`,
      version: 1,
      kind: "semantic",
      scope: "project:qinghe",
      title: `记忆条目 ${i + 1}`,
      text: `说明内容 ${i + 1}`,
      confirmed: true,
      updated_at: "2026-12-27T00:00:00Z",
    }));

    render(<MemoryView nodes={nodes} edges={[]} tombstones={[]} onRefresh={async () => {}} />);

    expect(screen.getByText(/已启用虚拟窗口（共 80 条）/)).toBeInTheDocument();
    const list = screen.getByRole("list", { name: "记忆节点列表" });
    expect(list).toBeInTheDocument();
    expect(screen.getAllByRole("listitem").length).toBeLessThan(30);
  });
});
