import { useMutation } from "@tanstack/react-query";
import { useCallback, useRef, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { formatBytes } from "~/lib/text";
import { mappedColumns, sniff, toCells, type Layout, type Mapping, type Scan } from "./model";
import {
  FileField,
  LayoutFields,
  PREVIEW_ROWS,
  previewCaption,
  ProgressLine,
  RowsTable,
  SAMPLE_BYTES,
} from "./parts";
import { head, scanFile } from "./run";

/** TableFile is a file read to its end, for the table its rows go to. */
export interface TableFile {
  file: File;
  layout: Layout;
  found: Scan;
}

/**
 * useTableFile reads a file whole each time one is chosen or its layout changes, the read before it stopped, and
 * gives onRead what it found. What was read of a file stays until it is read again in its new layout.
 */
export function useTableFile(onRead: (read: TableFile) => void) {
  const [read, setRead] = useState<TableFile | null>(null);
  const [asked, setAsked] = useState<{ file: File; layout?: Layout } | null>(null);
  const [percent, setPercent] = useState(0);
  const stop = useRef<AbortController | null>(null);
  const reading = useMutation({
    mutationFn: async ({ file, layout }: { file: File; layout?: Layout }): Promise<TableFile> => {
      const { signal } = (stop.current = new AbortController());
      const as = layout ?? sniff(await head(file, SAMPLE_BYTES));
      signal.throwIfAborted();
      setAsked({ file, layout: as });
      const found = await scanFile(file, as, PREVIEW_ROWS, signal, (bytes) =>
        setPercent(Math.floor((100 * bytes) / file.size)),
      );
      signal.throwIfAborted();
      return { file, layout: as, found };
    },
    onSuccess: (done) => {
      setRead(done);
      onRead(done);
    },
  });
  const { mutate, reset } = reading;
  const start = useCallback(
    (file: File, layout?: Layout) => {
      stop.current?.abort();
      if (!layout) {
        setRead(null);
      }
      setPercent(0);
      setAsked({ file, layout });
      mutate({ file, layout });
    },
    [mutate],
  );
  const clear = useCallback(() => {
    stop.current?.abort();
    setRead(null);
    setAsked(null);
    reset();
  }, [reset]);
  const { isPending: pending, error } = reading;
  return { read: error ? null : read, asked, percent, pending, error, start, clear };
}

/**
 * TableFileFields are where the file is chosen: the file, how a CSV file is read, and how far the reading is, with
 * why all of it is read.
 */
export function TableFileFields({
  source,
  why,
  emptyIsNull,
  disabled,
  onClear,
  onEmptyIsNull,
}: {
  source: ReturnType<typeof useTableFile>;
  why: string;
  emptyIsNull: boolean;
  disabled: boolean;
  onClear: () => void;
  onEmptyIsNull: (emptyIsNull: boolean) => void;
}) {
  const { asked, percent, pending, error } = source;
  return (
    <>
      <FileField
        disabled={disabled}
        onFile={(file) => {
          if (file) {
            source.start(file);
          } else {
            onClear();
          }
        }}
      />
      {error && <ErrorCallout title="The file was not understood" error={error} />}
      {asked?.layout && (
        <LayoutFields
          layout={asked.layout}
          emptyIsNull={emptyIsNull}
          disabled={disabled}
          onLayout={(layout) => source.start(asked.file, layout)}
          onEmptyIsNull={onEmptyIsNull}
        />
      )}
      {pending && asked && (
        <ProgressLine label="Reading progress" done={percent / 100}>
          Reading all {formatBytes(asked.file.size)}, {why}.
        </ProgressLine>
      )}
    </>
  );
}

/** FirstRows are a file's first rows as they will be inserted, under the columns they go to. */
export function FirstRows({
  read,
  mapping,
  emptyIsNull,
}: {
  read: TableFile;
  mapping: Mapping;
  emptyIsNull: boolean;
}) {
  const { rows } = read.found;
  const kept = mappedColumns(mapping);
  if (rows.length === 0 || kept.length === 0) {
    return null;
  }
  return (
    <RowsTable
      caption={previewCaption(rows.length)}
      columns={kept}
      rows={rows.map((row) => toCells(row, mapping, read.layout, emptyIsNull))}
    />
  );
}
