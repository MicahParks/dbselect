import { redirect } from "react-router";

import { fetchSession, lastConnection } from "~/lib/session";

export async function clientLoader() {
  const session = await fetchSession();
  if (session.connections.length === 0) {
    throw redirect("/connect");
  }
  const last = lastConnection();
  const target = session.connections.find((c) => c.id === last) ?? session.connections[0]!;
  throw redirect(`/c/${target.id}`);
}

export default function Home() {
  return null;
}
