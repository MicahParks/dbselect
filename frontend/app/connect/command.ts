/**
 * A password command is typed as one line and saved as a program and its arguments, which dbSelect runs as they
 * are. The line splits on spaces. A part in single or double quotes is taken as written, spaces included, and
 * parts that touch are one argument. Nothing else is special, since no shell reads the line: a backslash, $VAR,
 * ~, and | are ordinary characters.
 */
export function splitCommand(line: string): string[] {
  const argv: string[] = [];
  let argument = "";
  // begun tells an empty argument, written "", from no argument.
  let begun = false;
  let quote = "";
  for (const character of line) {
    if (quote !== "") {
      if (character === quote) {
        quote = "";
      } else {
        argument += character;
      }
    } else if (character === '"' || character === "'") {
      quote = character;
      begun = true;
    } else if (/\s/.test(character)) {
      if (begun) {
        argv.push(argument);
        argument = "";
        begun = false;
      }
    } else {
      argument += character;
      begun = true;
    }
  }
  if (begun) {
    argv.push(argument);
  }
  return argv;
}

/** joinCommand is the line that splits back into argv: what the form shows of a saved command. */
export function joinCommand(argv: string[]): string {
  return argv.map(quoted).join(" ");
}

function quoted(argument: string): string {
  if (argument !== "" && !/[\s"']/.test(argument)) {
    return argument;
  }
  if (!argument.includes('"')) {
    return `"${argument}"`;
  }
  if (!argument.includes("'")) {
    return `'${argument}'`;
  }
  // With both kinds of quote, each double quote goes in single quotes and the rest in double.
  return argument
    .split(/(")/)
    .filter((part) => part !== "")
    .map((part) => (part === '"' ? `'"'` : `"${part}"`))
    .join("");
}
