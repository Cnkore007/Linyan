export function validWeeklyCustomer(value: string) {
  return value.trim() === "" || /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/.test(value.trim());
}

export function WeeklyCustomerField({ value, disabled, onChange }: {
  value: string;
  disabled: boolean;
  onChange: (value: string) => void;
}) {
  const invalid = !validWeeklyCustomer(value);
  return (
    <label className="stack settings-field">
      客户标识（可选）
      <input className="field-input" aria-invalid={invalid} disabled={disabled} value={value} onChange={(event) => onChange(event.target.value)} />
      <small className={invalid ? "alert danger" : "muted"}>
        {invalid ? "请输入 1–128 个英文字母、数字或 . _ : -，首位必须为英文字母或数字。" : "同一客户的周报使用相同标识。留空时使用未标记的历史周报。"}
      </small>
    </label>
  );
}
