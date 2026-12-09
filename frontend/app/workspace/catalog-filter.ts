import type { Schema } from "~/gen/dbselect/v1/catalog_pb";

/**
 * filterSchemas keeps what needle names: a package it names whole, else the package's routines it names, and a
 * schema it names whole where it names nothing in it.
 */
export function filterSchemas(schemas: Schema[], needle: string): Schema[] {
  if (needle === "") {
    return schemas;
  }
  const match = (name: string) => name.toLowerCase().includes(needle);
  const out: Schema[] = [];
  for (const s of schemas) {
    const copy: Schema = {
      ...s,
      relations: s.relations.filter((r) => match(r.name)),
      routines: s.routines.filter((r) => match(r.name)),
      sequences: s.sequences.filter((r) => match(r.name)),
      enumTypes: s.enumTypes.filter((r) => match(r.name)),
      packages: s.packages.flatMap((p) => {
        if (match(p.name)) {
          return [p];
        }
        const routines = p.routines.filter((r) => match(r.name));
        return routines.length > 0 ? [{ ...p, routines }] : [];
      }),
    };
    if (schemaSize(copy) > 0) {
      out.push(copy);
    } else if (match(s.name)) {
      out.push(s);
    }
  }
  return out;
}

export function schemaSize(s: Schema): number {
  return (
    s.relations.length +
    s.routines.length +
    s.sequences.length +
    s.enumTypes.length +
    s.packages.length
  );
}
