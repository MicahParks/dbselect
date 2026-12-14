import { type Timestamp, timestampDate } from "@bufbuild/protobuf/wkt";
import { keepPreviousData, useQuery } from "@tanstack/react-query";

import { NoteKind, type Note, type Release } from "~/gen/dbselect/release/v1/release_pb";
import type { LicenseStatus } from "~/gen/dbselect/v1/license_service_pb";
import { UpdateMethod } from "~/gen/dbselect/v1/update_service_pb";
import { queryClient, updateClient } from "./api";
import { day, thisBuild, updateEnd, useLicense } from "./license";

export const DOWNLOAD_URL = "https://dbselect.app/download";
export const RELEASES_URL = "https://dbselect.app/releases";

/** NOTES_SHOWN is how many releases' notes the update dialog shows; the site lists the rest. */
export const NOTES_SHOWN = 3;

const HOUR_MS = 3_600_000;
/** While a check is due or under way, the window asks again this often, so its answer is seen as it lands. */
const CHECKING_MS = 2000;

const UPDATE_KEY = ["update"];

/**
 * useUpdate is what the last list of versions offers this install; only the binary fetches the list. It is
 * asked again each hour, and for each license: a key just activated may cover a release the last did not.
 */
export function useUpdate() {
  const status = useLicense().data;
  return useQuery({
    queryKey: [...UPDATE_KEY, status?.state, status?.license?.id],
    queryFn: () => updateClient.getUpdate({}),
    enabled: status !== undefined,
    placeholderData: keepPreviousData,
    refetchInterval: (query) => (query.state.data?.checking ? CHECKING_MS : HOUR_MS),
  });
}

export function refreshUpdate() {
  return queryClient.invalidateQueries({ queryKey: UPDATE_KEY });
}

/** Manager is a package manager that updates an install, and the command that does. */
type Manager = { name: string; command: string };

const MANAGERS: Partial<Record<UpdateMethod, Manager>> = {
  [UpdateMethod.FLATPAK]: { name: "Flatpak", command: "flatpak update app.dbselect.dbSelect" },
  [UpdateMethod.HOMEBREW]: { name: "Homebrew", command: "brew upgrade --cask dbselect" },
  [UpdateMethod.APT]: {
    name: "apt",
    command: "sudo apt update && sudo apt install --only-upgrade dbselect",
  },
  [UpdateMethod.DNF]: { name: "dnf", command: "sudo dnf upgrade dbselect" },
  [UpdateMethod.SCOOP]: { name: "Scoop", command: "scoop update dbselect" },
};

/** manager is the package manager that updates this install, or undefined for one updated from the download page. */
export function manager(method: UpdateMethod): Manager | undefined {
  return MANAGERS[method];
}

/** released is the day a release was made, in UTC, as the server counts a license's days. */
function released(release: Release, year = true): string {
  return day(release.releaseTime && timestampDate(release.releaseTime), year);
}

/** releaseHeading names a release among several in the update dialog's notes. */
export function releaseHeading(release: Release): string {
  return `${release.version} · ${released(release, false)}`;
}

const KINDS: { kind: NoteKind; label: string }[] = [
  { kind: NoteKind.SECURITY, label: "Security" },
  { kind: NoteKind.NEW, label: "New" },
  { kind: NoteKind.IMPROVED, label: "Improved" },
  { kind: NoteKind.FIXED, label: "Fixed" },
];

/** noteGroups are a release's notes by kind, in the order the changelog sets, with no empty group. */
export function noteGroups(release: Release): { label: string; notes: Note[] }[] {
  return KINDS.map(({ kind, label }) => ({
    label,
    notes: release.notes.filter((n) => n.kind === kind),
  })).filter((g) => g.notes.length > 0);
}

/** noted are the releases with notes to show, of those updating brings. */
export function noted(releases: Release[]): Release[] {
  return releases.filter((r) => r.summary !== "" || r.notes.length > 0);
}

/** offeredWords are the offered release's day and this build's, the build as the License dialog words it. */
export function offeredWords(offered: Release, status: LicenseStatus | undefined): string {
  const words = `Released ${released(offered)}.`;
  return status?.version ? `${words} You run ${thisBuild(status)}.` : words;
}

/** renewalWords tell of a later release that came after the license key's updates ended. */
export function renewalWords(renewal: Release, status: LicenseStatus | undefined): string {
  const end = day(updateEnd(status?.license));
  return `${renewal.version}, released ${released(renewal)}, came after your key's updates ended on ${end}: a renewed key covers it.`;
}

/** checkedWords are when the list of versions was last fetched, in UTC. */
export function checkedWords(time: Timestamp | undefined): string {
  if (!time) return "";
  const at = timestampDate(time).toLocaleString(undefined, {
    timeZone: "UTC",
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  });
  return `Checked ${at} UTC.`;
}
