import { faFolder } from "@fortawesome/sharp-solid-svg-icons/faFolder";

import type { FolderFile } from "~/gen/dbselect/v1/folder_pb";
import { type Dir, subfolderOf } from "~/lib/folder";
import type { SideGroup, SideItem } from "./side-list";

/**
 * filed lays a sidebar list out: the folder's top files, each of its subfolders under a row of its own, and last
 * what is still kept in the config file. With no folder the list is as it comes.
 */
export function filed<T extends { id: string; file?: FolderFile; saved?: boolean }>(
  dir: Dir,
  all: T[],
  itemOf: (item: T) => SideItem,
  folder: boolean,
): { top: SideItem[]; groups: SideGroup[] } {
  if (!folder) {
    return { top: all.map(itemOf), groups: [] };
  }
  const subfolders = new Map<string, SideItem[]>();
  const top: SideItem[] = [];
  const config: SideItem[] = [];
  for (const item of all) {
    const subfolder = item.file ? subfolderOf(item.id) : "";
    if (subfolder !== "") {
      subfolders.set(subfolder, [...(subfolders.get(subfolder) ?? []), itemOf(item)]);
    } else if (item.file || item.saved === false) {
      top.push(itemOf(item));
    } else {
      config.push(itemOf(item));
    }
  }
  const groups: SideGroup[] = [...subfolders]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([label, items]) => ({ key: `${dir}/${label}`, label, icon: faFolder, items }));
  groups.push({ key: `${dir}:config`, label: "In the config file", items: config });
  return { top, groups };
}
