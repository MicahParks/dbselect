// The line the binary logs as it gives up, whose error is written for the customer.
const GAVE_UP = /\blevel=ERROR msg="dbselect exited" error=("(?:[^"\\]|\\.)*"|\S+)$/;

/**
 * whyItStopped is what the error box says of a binary that exited with code before it answered: the error it gave up
 * on, as a sentence, else the last lines it logged.
 */
export function whyItStopped(name, code, lines) {
  const error = GAVE_UP.exec(lines.at(-1) ?? "")?.[1];
  const said = error && unquoted(error);
  if (!said) return `${name} exited with code ${code}.\n${lines.join("\n")}`;
  return said[0].toUpperCase() + said.slice(1) + (/[.!?]$/.test(said) ? "" : ".");
}

// Go quotes as JSON does, but for characters no message holds: one of those leaves the line as it is.
function unquoted(value) {
  if (!value.startsWith('"')) return value;
  try {
    return JSON.parse(value);
  } catch {
    return undefined;
  }
}
