import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { toJsonString } from "@bufbuild/protobuf";
import { keepPreviousData, useMutation, useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { type DataFile, DataFileSchema, type FilePreview } from "~/gen/dbselect/v1/files_pb";
import { client } from "~/lib/api";
import { countOf } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";

/** ReadAsProps are what a kind of file's own part of the dialog is given. */
export interface ReadAsProps<Of> {
  file: Of;
  onClose: () => void;
  onRead: (file: DataFile) => Promise<unknown>;
}

/** Hint is a field's, which begins with what else there is to say and ends with what was detected. */
export function Hint({ was, children }: { was?: string; children?: ReactNode }) {
  return was || children ? (
    <span slot="hint">
      {children}
      {was && ` Detected: ${was}.`}
    </span>
  ) : undefined;
}

/**
 * ReadAsFrame is what the dialog is for every kind of file: the lead, the kind's fields, the first rows as they read
 * them, and the ways out of it.
 */
export function ReadAsFrame({
  shown,
  asked,
  detected = false,
  valid = true,
  changed = true,
  adds = false,
  previews = valid,
  preview: drawn = (preview) => <PreviewTable preview={preview} />,
  count = true,
  onDetected,
  onClose,
  onRead,
  children,
}: {
  /** shown is the file as its first rows are read for the preview. */
  shown: DataFile;
  /** asked is the file as Read again reads it. */
  asked: DataFile;
  /** detected says that the choices are what was detected, and changed that they are not how it is read now. */
  detected?: boolean;
  valid?: boolean;
  changed?: boolean;
  /** adds says that another table is read out of the file, beside the one there is. */
  adds?: boolean;
  /** previews says that shown can be read, whether or not all of the form is filled. */
  previews?: boolean;
  preview?: (preview: FilePreview | undefined) => ReactNode;
  count?: boolean;
  onDetected?: () => void;
  onClose: () => void;
  onRead: (file: DataFile) => Promise<unknown>;
  children: ReactNode;
}) {
  const connectionId = useWorkspace().connection.id;
  const preview = useQuery({
    queryKey: ["previewFile", connectionId, toJsonString(DataFileSchema, shown)],
    queryFn: async () => (await client.previewFile({ file: shown, connectionId })).preview,
    enabled: previews,
    placeholderData: keepPreviousData,
    staleTime: 0,
    gcTime: 0,
  });
  const read = useMutation({ mutationFn: () => onRead(asked), onSuccess: onClose });
  const columns = preview.data?.result?.columns.length ?? 0;
  return (
    <>
      <div className="wa-stack wa-gap-l read-as">
        <p className="text-quiet read-as-lead">
          {adds
            ? "The table is read out of the file, beside the ones there are. The file is not changed."
            : "Changing this reads the file again from its start. The file is not changed."}
        </p>
        {children}
        <section className="wa-stack wa-gap-2xs" aria-label="Preview">
          <span className="eyebrow">Preview</span>
          {preview.error ? (
            <ErrorCallout title="It does not read this way" error={preview.error} />
          ) : (
            <div
              className="read-as-preview"
              data-busy={preview.isFetching}
              aria-busy={preview.isFetching}
              tabIndex={0}
              role="region"
              aria-label="The first rows"
            >
              {drawn(preview.data)}
            </div>
          )}
          {count && columns > 0 && (
            <span className="text-quiet read-as-count">{countOf(columns, "column")}</span>
          )}
        </section>
        {read.error && (
          <ErrorCallout
            title={adds ? "The table was not added" : "The file was not read again"}
            error={read.error}
          />
        )}
      </div>
      {onDetected && (
        <wa-button
          slot="footer"
          className="dialog-footer-start"
          appearance="plain"
          disabled={detected}
          onClick={onDetected}
        >
          Use what was detected
        </wa-button>
      )}
      <wa-button slot="footer" appearance="plain" onClick={onClose}>
        Cancel
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        className="cta"
        disabled={!valid || !changed}
        loading={read.isPending}
        onClick={() => read.mutate()}
      >
        {adds ? "Add table" : "Read again"}
      </wa-button>
    </>
  );
}

/** PreviewTable is the first rows as the choices read them. */
export function PreviewTable({ preview }: { preview: FilePreview | undefined }) {
  return (
    <table className="mono">
      <thead>
        <tr>
          {preview?.result?.columns.map((c) => (
            <th key={c.name} scope="col">
              {c.name}
            </th>
          ))}
        </tr>
      </thead>
      <tbody>
        {preview?.result?.rows.map((row, i) => (
          <tr key={i}>
            {row.cells.map((cell, j) => (
              <td key={j}>
                {cell.note !== "" || cell.absent || cell.isNull ? (
                  <span className="text-quiet">
                    {cell.note || (cell.absent ? "no field" : "NULL")}
                  </span>
                ) : (
                  cell.text
                )}
              </td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  );
}
