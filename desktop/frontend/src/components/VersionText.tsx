interface VersionTextProps {
  before: string;
  after: string;
  beforeLabel: string;
  afterLabel: string;
}

export function VersionText({ before, after, beforeLabel, afterLabel }: VersionTextProps) {
  if (before === after) return <p className="muted">两份文本一致。</p>;
  const previous = before.split("\n");
  const next = after.split("\n");
  let prefix = 0;
  while (prefix < previous.length && prefix < next.length && previous[prefix] === next[prefix]) prefix++;
  let suffix = 0;
  while (suffix < previous.length - prefix && suffix < next.length - prefix && previous.at(-suffix - 1) === next.at(-suffix - 1)) suffix++;

  return (
    <div className="grid-2">
      {[{ label: beforeLabel, lines: previous }, { label: afterLabel, lines: next }].map(({ label, lines }, index) => (
        <div key={index} className="stack">
          <strong>{label}</strong>
          <pre className="text-preview-code" style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere", maxHeight: "20rem", overflow: "auto" }}>
            {lines.slice(0, prefix).map((line) => `${line}\n`)}<mark>{lines.slice(prefix, lines.length - suffix).map((line) => `${line}\n`)}</mark>{lines.slice(lines.length - suffix).join("\n")}
          </pre>
        </div>
      ))}
    </div>
  );
}
