import { useId, useState } from "react";

type NativeDialogs = {
  ChooseFile: () => Promise<string>;
  ChooseDirectory: () => Promise<string>;
};

type PathFieldProps = {
  label: string;
  kind: "file" | "directory";
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
};

export function boundedError(error: unknown, fallback: string): string {
  const message = error instanceof Error ? error.message.trim() : "";
  return message ? message.slice(0, 240) : fallback;
}

export function PathField({ label, kind, value, onChange, disabled }: PathFieldProps) {
  const id = useId();
  const [choosing, setChoosing] = useState(false);
  const [error, setError] = useState("");
  const dialogs = (window as Window & { go?: { main?: { DesktopDialogs?: NativeDialogs } } }).go?.main?.DesktopDialogs;

  async function choose() {
    if (!dialogs) return;
    setChoosing(true);
    setError("");
    try {
      const path = await (kind === "file" ? dialogs.ChooseFile() : dialogs.ChooseDirectory());
      if (path) onChange(path);
    } catch {
      setError("无法打开系统选择器。可以直接填写本机路径。");
    } finally {
      setChoosing(false);
    }
  }

  return (
    <div className="stack settings-field">
      <label className="muted" htmlFor={id}>{label}</label>
      <div className="path-field">
        <input
          id={id}
          className="field-input"
          value={value}
          placeholder="填写绝对路径"
          disabled={disabled || choosing}
          onChange={(event) => {
            setError("");
            onChange(event.target.value);
          }}
        />
        {dialogs && (
          <button type="button" className="btn" disabled={disabled || choosing} onClick={() => void choose()}>
            {kind === "file" ? "选择文件…" : "选择文件夹…"}
          </button>
        )}
      </div>
      {error && <div className="alert danger" role="alert">{error}</div>}
    </div>
  );
}
