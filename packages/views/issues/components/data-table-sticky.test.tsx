import { render } from "@testing-library/react";
import {
  getCoreRowModel,
  useReactTable,
  type ColumnDef,
} from "@tanstack/react-table";
import { describe, expect, it, vi } from "vitest";
import { DataTable } from "@multica/ui/components/ui/data-table";

// jsdom has no layout, so the real virtualizer sees a zero-height viewport and
// renders nothing. The stand-in keeps measureElement pointed at a spy, which is
// the hook rows have to reach for their height to be corrected.
const measured = vi.hoisted(() => [] as (HTMLElement | null)[]);
vi.mock("@tanstack/react-virtual", () => ({
  useVirtualizer: ({ count }: { count: number }) => ({
    getVirtualItems: () =>
      Array.from({ length: count }, (_, index) => ({
        index,
        key: index,
        start: index * 41,
        end: (index + 1) * 41,
        size: 41,
      })),
    getTotalSize: () => count * 41,
    measureElement: (element: HTMLElement | null) => measured.push(element),
  }),
}));

type Row = {
  title: string;
  status: string;
};

const columns: ColumnDef<Row>[] = [
  { accessorKey: "title", header: "Issue" },
  { accessorKey: "status", header: "Status" },
];

function VirtualizedTable() {
  const table = useReactTable({
    data: [
      { title: "First", status: "todo" },
      { title: "Second", status: "done" },
    ],
    columns,
    getCoreRowModel: getCoreRowModel(),
  });

  return (
    <DataTable
      table={table}
      virtualizeRows
      // Exercises both paths: a standard row and one the caller builds.
      renderRow={(row) =>
        row.index === 1 ? (
          <tr data-slot="custom-row">
            <td colSpan={2}>Group header</td>
          </tr>
        ) : null
      }
    />
  );
}

describe("DataTable pinned columns", () => {
  it("tags every virtualized row so it reports its own height", () => {
    render(<VirtualizedTable />);

    // Group headers and end-of-column footers are shorter than a data row, so
    // one estimate for all of them drifts from the real layout as they
    // accumulate. Both the standard rows and the ones renderRow builds have to
    // carry data-index and the measuring ref for the virtualizer to correct it.
    const rows = document.querySelectorAll("tbody tr[data-index]");
    expect(rows.length).toBe(2);
    expect([...rows].map((row) => row.getAttribute("data-index"))).toEqual([
      "0",
      "1",
    ]);
    expect(document.querySelector('tbody tr[data-slot="custom-row"]')).toHaveAttribute(
      "data-index",
    );
    expect(measured.filter(Boolean).length).toBe(2);
  });
});
