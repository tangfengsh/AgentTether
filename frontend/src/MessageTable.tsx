import React, { useEffect, useRef, useState, type CSSProperties } from "react";

import { label } from "./i18n";
import { CopyBlock } from "./MessageBlocks";
import { tableCellHeading, type MessageTableProps } from "./messageMarkup";
import { Action } from "./ui";

export function MessageTable({ table, renderCell }: MessageTableProps) {
  const [showRows, setShowRows] = useState(false);
  const [scrollable, setScrollable] = useState(false);
  const scroll = useRef<HTMLDivElement>(null);
  const { headers, rows, align, source } = table;

  useEffect(() => {
    const element = scroll.current;
    if (!element) return;
    const update = () => setScrollable(element.scrollWidth > element.clientWidth + 1);
    update();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(update);
    observer.observe(element);
    if (element.firstElementChild) observer.observe(element.firstElementChild);
    return () => observer.disconnect();
  }, [showRows]);

  return <div className="message-table" data-testid="message-table" data-rows={showRows}
    style={{ "--message-table-min-width": `${100 + (headers.length - 1) * 165}px` } as CSSProperties}>
    <div className="message-table-actions">
      {scrollable && <span className="message-table-hint">{label("左右滑动查看各列")}</span>}
      {rows.length > 0 && <div className="message-table-toggle">
        <Action label={label(showRows ? "返回表格" : "按行查看")} kind="quiet" onPress={() => setShowRows((value) => !value)} />
      </div>}
      <CopyBlock text={source} title={label("复制表格")} />
    </div>
    <div ref={scroll} className="message-table-scroll" tabIndex={0}>
      <table role="table" className="message-table-grid" data-multicolumn={headers.length > 2}
        data-wide={headers.length > 4}>
        <thead role="rowgroup"><tr role="row">{headers.map((header, index) => <th key={index} role="columnheader" scope="col"
          data-align={align[index]}>{renderCell(header)}</th>)}</tr></thead>
        <tbody role="rowgroup">{rows.map((row, index) => <tr key={index} role="row">
          {headers.map((header, column) => {
            const Cell = column === 0 ? "th" : "td";
            return <Cell key={column} role={column === 0 ? "rowheader" : "cell"} scope={column === 0 ? "row" : undefined}
              data-align={align[column]}>
              {!!header && <span aria-hidden="true" className="message-table-cell-label">{tableCellHeading(header)}</span>}
              <div className="message-table-cell-value">{renderCell(row[column] ?? "")}</div>
            </Cell>;
          })}
        </tr>)}</tbody>
      </table>
    </div>
  </div>;
}
