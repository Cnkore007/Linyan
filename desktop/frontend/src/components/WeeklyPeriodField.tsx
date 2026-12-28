import { useId } from "react";
import type { WeeklyPeriod } from "../types/linyan";

const emptyPeriod: WeeklyPeriod = { start: "", end: "", time_zone: "UTC" };
const zoneExamples = ["UTC", "Asia/Shanghai", "Asia/Tokyo", "Europe/London", "Europe/Paris", "America/New_York", "America/Los_Angeles"];

function validDate(value: string) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value) || value.startsWith("0000")) return false;
  const date = new Date(`${value}T00:00:00Z`);
  return !Number.isNaN(date.getTime()) && date.toISOString().slice(0, 10) === value;
}

function validZone(value: string) {
  if (!/^[A-Za-z][A-Za-z0-9_+/-]*$/.test(value) || value === "Local") return false;
  try {
    new Intl.DateTimeFormat("en", { timeZone: value });
    return true;
  } catch {
    return false;
  }
}

export function weeklyPeriodError(period: WeeklyPeriod | null) {
  if (!period) return "";
  if (!validDate(period.start) || !validDate(period.end)) return "请选择开始日期和结束日期。";
  if (period.end < period.start) return "结束日期需在开始日期当天或之后。";
  if (!validZone(period.time_zone)) return "请输入有效的时区，例如 UTC 或 Asia/Shanghai。";
  return "";
}

export function sameWeeklyPeriod(left: WeeklyPeriod | null, right: WeeklyPeriod | null) {
  return left?.start === right?.start && left?.end === right?.end && left?.time_zone === right?.time_zone;
}

export function WeeklyPeriodField({ value, disabled, onChange }: {
  value: WeeklyPeriod | null;
  disabled: boolean;
  onChange: (value: WeeklyPeriod | null) => void;
}) {
  const listID = useId();
  const error = weeklyPeriodError(value);
  return (
    <fieldset className="stack">
      <legend>周报日期范围</legend>
      <label className="toggle"><input type="checkbox" disabled={disabled} checked={value !== null} onChange={(event) => onChange(event.target.checked ? { ...emptyPeriod } : null)} />指定日期和时区</label>
      {value ? <>
        <label className="stack settings-field">开始日期
          <input className="field-input" type="date" disabled={disabled} value={value.start} onChange={(event) => onChange({ ...value, start: event.target.value })} />
        </label>
        <label className="stack settings-field">结束日期
          <input className="field-input" type="date" disabled={disabled} value={value.end} onChange={(event) => onChange({ ...value, end: event.target.value })} />
        </label>
        <label className="stack settings-field">周报时区
          <input className="field-input" list={listID} spellCheck={false} disabled={disabled} value={value.time_zone} onChange={(event) => onChange({ ...value, time_zone: event.target.value.trim() })} />
          <datalist id={listID}>{zoneExamples.map((zone) => <option key={zone} value={zone} />)}</datalist>
        </label>
        <small className="muted">范围包含开始和结束日期当天，按所选时区计算。</small>
        {error && <small className="alert warn">{error}</small>}
      </> : <small className="muted">默认使用最近七天（UTC）。</small>}
    </fieldset>
  );
}
