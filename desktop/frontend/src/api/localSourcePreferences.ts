import type { LocalSourceSelection } from "../types/linyan";

const storageKey = "linyan.local-source-preferences";

export function isAbsoluteLocalPath(path: string): boolean {
  return path.startsWith("/") || /^[a-z]:[\\/]/i.test(path) || path.startsWith("\\\\");
}

export function readLocalSourcePreferences(): LocalSourceSelection[] {
  try {
    const entries: unknown = JSON.parse(window.localStorage.getItem(storageKey) ?? "[]");
    if (!Array.isArray(entries)) return [];
    return entries.filter((entry) =>
      entry && (entry.kind === "git" || entry.kind === "folder") &&
      typeof entry.path === "string" && isAbsoluteLocalPath(entry.path),
    );
  } catch {
    return [];
  }
}

export function saveLocalSourcePreferences(entries: LocalSourceSelection[]): void {
  window.localStorage.setItem(storageKey, JSON.stringify(entries));
}
