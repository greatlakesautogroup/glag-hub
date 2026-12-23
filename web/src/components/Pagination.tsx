import { ArrowRightOutlined, LeftOutlined, RightOutlined } from "@ant-design/icons";
import { Button } from "antd";
import { maxPage, pageSize, pageSizes } from "../api/directory.ts";

export function Pagination({ page, total, onChange, size = pageSize, resize }: {
  page: number; total: number; onChange: (next: number) => void; size?: number; resize?: (size: number) => void;
}) {
  const pages = Math.min(maxPage, Math.ceil(total / size));
  if (pages <= 1 && (!resize || size === pageSize)) return null;
  const offset = (page - 1) * size;
  return (
    <div className="pagination">
      <span>{offset + 1}–{Math.min(offset + size, total)} of {total.toLocaleString()}</span>
      {resize && <select aria-label="Users per page" value={size} onChange={event => resize(Number(event.target.value))}>
        {pageSizes.map(n => <option key={n} value={n}>{n} per page</option>)}
      </select>}
      {pages > 1 && <div className="page-controls">
        <Button icon={<LeftOutlined aria-hidden="true" />} aria-label="Previous page" disabled={page === 1}
          onClick={() => onChange(page - 1)} />
        <form key={page} onSubmit={event => {
          event.preventDefault();
          const next = Number(new FormData(event.currentTarget).get("page"));
          if (next !== page && Number.isInteger(next) && next > 0 && next <= pages) onChange(next);
        }}>
          <input aria-label="Page number" inputMode="numeric" type="number" min={1} max={pages} defaultValue={page}
            name="page" required onFocus={event => event.target.select()} />
          <span>of {pages}</span>
          <button type="submit" aria-label="Go to page"><ArrowRightOutlined aria-hidden="true" /></button>
        </form>
        <Button icon={<RightOutlined aria-hidden="true" />} aria-label="Next page" disabled={page >= pages}
          onClick={() => onChange(page + 1)} />
      </div>}
    </div>
  );
}
