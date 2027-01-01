/** Facts are what a dump says of itself, each a name and its value, which is empty where the file states none. */
export function Facts({ facts }: { facts: [string, string][] }) {
  return (
    <dl className="fact-tiles dump-tiles">
      {facts.map(([name, value]) => (
        <div key={name} className="fact-tile">
          <dt className="eyebrow">{name}</dt>
          <dd className={value === "" ? "text-quiet" : undefined}>{value || "not stated"}</dd>
        </div>
      ))}
    </dl>
  );
}
