/** Findable is what the command palette searches: a label, and words that find it beside its own. */
export interface Findable {
  group: string;
  label: string;
  detail?: string;
  keywords?: string;
}

/**
 * search is the commands a typed text finds, best first: every word typed must be somewhere in the command's
 * label, detail, or keywords, and one whose label begins with the text, or has a word that does, comes before
 * one that only holds it. With nothing typed it is each group's first `each`, in the order given.
 */
export function search<T extends Findable>(commands: T[], text: string, limit = 60, each = 6): T[] {
  const words = text.toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) {
    const taken = new Map<string, number>();
    return commands
      .filter((command) => {
        const count = taken.get(command.group) ?? 0;
        taken.set(command.group, count + 1);
        return count < each;
      })
      .slice(0, limit);
  }
  const typed = words.join(" ");
  const found: { command: T; score: number; at: number }[] = [];
  commands.forEach((command, at) => {
    const label = command.label.toLowerCase();
    const all = `${label} ${command.detail?.toLowerCase() ?? ""} ${command.keywords?.toLowerCase() ?? ""}`;
    if (!words.every((word) => all.includes(word))) {
      return;
    }
    const score = label.startsWith(typed)
      ? 0
      : wordStart(label, typed)
        ? 1
        : words.every((word) => label.includes(word))
          ? 2
          : 3;
    found.push({ command, score, at });
  });
  return found
    .sort(
      (a, b) => a.score - b.score || a.command.label.length - b.command.label.length || a.at - b.at,
    )
    .slice(0, limit)
    .map((f) => f.command);
}

/** wordStart is whether text begins a word of label: after a space, a dot, an underscore, or a dash. */
function wordStart(label: string, text: string): boolean {
  let from = label.indexOf(text);
  while (from > 0) {
    if (" ._-/".includes(label[from - 1]!)) {
      return true;
    }
    from = label.indexOf(text, from + 1);
  }
  return false;
}

/** grouped keeps found commands in order and gathers each group's under the group of its first. */
export function grouped<T extends Findable>(found: T[]): { group: string; commands: T[] }[] {
  const groups: { group: string; commands: T[] }[] = [];
  for (const command of found) {
    const group = groups.find((g) => g.group === command.group);
    if (group) {
      group.commands.push(command);
    } else {
      groups.push({ group: command.group, commands: [command] });
    }
  }
  return groups;
}
