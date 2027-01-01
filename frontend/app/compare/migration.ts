/**
 * downOf names the down beside its up: shop.up.sql's is shop.down.sql, V7__up.sql's V7__down.sql, and a name that
 * says neither gets the word before its extension.
 */
export function downOf(up: string): string {
  const [, folder, name] = /^(.*[\\/])?([^\\/]*)$/.exec(up) ?? ["", "", up];
  if (!name) {
    return "";
  }
  const said = name.replace(
    /(^|[._-])(up)(?=[._-]|$)(?!.*[._-]up(?=[._-]|$))/i,
    (_, before: string, word: string) =>
      before + (word === "UP" ? "DOWN" : word === "Up" ? "Down" : "down"),
  );
  return (folder ?? "") + (said === name ? name.replace(/(\.[^.]*)?$/, ".down$1") : said);
}
