import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { faFileCircleXmark } from "@fortawesome/sharp-solid-svg-icons/faFileCircleXmark";
import { faFolderOpen } from "@fortawesome/sharp-solid-svg-icons/faFolderOpen";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId, useState } from "react";

import { EmptyState } from "~/components/feedback";
import {
  SchemaFileAbsenceKind,
  type SchemaFileProblem,
  SchemaFileProblemKind,
  type SchemaFileReport,
} from "~/gen/dbselect/v1/schema_compare_pb";
import { countOf, listOf } from "~/lib/text";
import type { SourceFile } from "./files";

/** leavesOut says how many of the file's columns the changes are without, or nothing where they have them all. */
export function leavesOut(report: SchemaFileReport | undefined, engine: string): string {
  const typed = report?.leftOut.filter((c) => !c.default).length ?? 0;
  const defaulted = (report?.leftOut.length ?? 0) - typed;
  return [
    typed > 0 &&
      `${countOf(typed, "column is", "columns are")} left out: ${engine} does not know ${typed === 1 ? "its type" : "their types"}.`,
    defaulted > 0 &&
      `${countOf(defaulted, "column is", "columns are")} left out for ${defaulted === 1 ? "its default" : "their defaults"}.`,
  ]
    .filter((part) => part !== false)
    .join(" ");
}

/** FileProblem stands in for the differences of a file that cannot be compared: what is wrong, and the ways on. */
export function FileProblem({
  file,
  problem,
  reading,
  onAgain,
  onChoose,
}: {
  file: SourceFile;
  problem: SchemaFileProblem;
  reading: boolean;
  onAgain: () => void;
  onChoose: () => void;
}) {
  const choose = (label: string, brand: boolean) => (
    <wa-button
      size="s"
      appearance={brand ? "accent" : "outlined"}
      variant={brand ? "brand" : "neutral"}
      onClick={onChoose}
    >
      <span slot="start">
        <FontAwesomeIcon icon={faFolderOpen} />
      </span>
      {label}
    </wa-button>
  );
  const again = (
    <wa-button size="s" appearance="outlined" loading={reading} onClick={onAgain}>
      <span slot="start">
        <FontAwesomeIcon icon={faArrowsRotate} />
      </span>
      Read it again
    </wa-button>
  );
  if (problem.kind === SchemaFileProblemKind.GONE) {
    return (
      <EmptyState
        icon={faFileCircleXmark}
        title={`${file.name} is no longer there`}
        actions={
          <>
            {choose("Choose a file", true)}
            {again}
          </>
        }
      >
        It was moved, renamed, or deleted: <span className="mono file-path">{file.path}</span>
      </EmptyState>
    );
  }
  if (problem.kind === SchemaFileProblemKind.EMPTY) {
    return (
      <EmptyState
        icon={faFileCircleXmark}
        title="The file names no table"
        actions={
          <>
            {again}
            {choose("Choose another file", false)}
          </>
        }
      >
        A compare needs at least one Table in it.
      </EmptyState>
    );
  }
  return (
    <wa-callout variant="danger" className="enter file-problem" role="alert">
      <span slot="icon">
        <FontAwesomeIcon icon={faTriangleExclamation} />
      </span>
      <strong>The file could not be read as {file.kind.label}</strong>
      <p className="mono file-problem-text">
        {problem.line > 0 && `Line ${problem.line}, column ${problem.column}: `}
        {problem.message}
      </p>
      <div className="wa-cluster wa-gap-xs">
        {again}
        {choose("Choose another file", false)}
      </div>
    </wa-callout>
  );
}

/** absences are what the target has and the file does not, counted by what they are. */
function absences(report: SchemaFileReport): string {
  const count = (kind: SchemaFileAbsenceKind) =>
    report.absent.filter((a) => a.kind === kind).length;
  const tables = count(SchemaFileAbsenceKind.TABLE);
  const columns = count(SchemaFileAbsenceKind.COLUMN);
  const others = report.absent.length - tables - columns;
  return listOf([
    ...(tables > 0 ? [countOf(tables, "table")] : []),
    ...(columns > 0 ? [countOf(columns, "column")] : []),
    ...(others > 0 ? [countOf(others, "other thing")] : []),
  ]);
}

/** NotInFile counts what the target has that the file does not say, and names it on asking: none of it is a change. */
export function NotInFile({
  report,
  targetName,
}: {
  report: SchemaFileReport;
  targetName: string;
}) {
  const [open, setOpen] = useState(false);
  const list = useId();
  if (report.absent.length === 0) {
    return null;
  }
  return (
    <>
      <p className="file-absent">
        <span>
          {absences(report)} {report.absent.length === 1 ? "is" : "are"} in{" "}
          <span className="mono">{targetName}</span> and not in the file.
        </span>
        <wa-button
          size="s"
          appearance="plain"
          aria-expanded={open}
          aria-controls={open ? list : undefined}
          onClick={() => setOpen(!open)}
        >
          <span slot="start">
            <FontAwesomeIcon icon={open ? faChevronDown : faChevronRight} />
          </span>
          {open ? "Hide them" : "Show them"}
        </wa-button>
      </p>
      {open && (
        <ul id={list} className="file-absent-list mono enter" aria-label="In the target alone">
          {report.absent.map((a, i) => (
            <li key={i}>{a.name}</li>
          ))}
        </ul>
      )}
    </>
  );
}

/**
 * FileNotes are over the differences a file makes: that it drops nothing, what the target alone has, the columns
 * the engine does not take, and what else of the file is not compared.
 */
export function FileNotes({
  file,
  report,
  targetName,
  engine,
}: {
  file: SourceFile;
  report: SchemaFileReport;
  targetName: string;
  engine: string;
}) {
  const typed = report.leftOut.filter((c) => !c.default);
  const defaulted = report.leftOut.filter((c) => c.default);
  return (
    <div className="file-notes">
      <div className="file-note">
        <p>
          A {file.kind.noun} is taken as what to add or change, never as what to drop. What is in{" "}
          <span className="mono">{targetName}</span> and not in the file is not a difference.
        </p>
        <NotInFile report={report} targetName={targetName} />
      </div>
      {report.leftOut.length > 0 && (
        <wa-callout variant="warning">
          <span slot="icon">
            <FontAwesomeIcon icon={faTriangleExclamation} />
          </span>
          <strong>
            {typed.length > 0
              ? `${countOf(typed.length, "column has", "columns have")} a type ${engine} does not know`
              : `${countOf(defaulted.length, "column has", "columns have")} a default that is not one`}
          </strong>
          <p>They are left out of the compare. Change them in the file and read it again.</p>
          <ul className="file-columns">
            {report.leftOut.map((c, i) => (
              <li key={i}>
                <span className="mono">
                  {c.table}.{c.column}
                </span>{" "}
                <span>
                  {c.default ? "default" : "type"} <span className="mono">{c.text}</span>
                </span>{" "}
                <span className="text-quiet">
                  line {c.line}: {c.reason}
                </span>
              </li>
            ))}
          </ul>
        </wa-callout>
      )}
      {report.notes.length > 0 && (
        <wa-callout variant="neutral" size="s">
          <strong>{countOf(report.notes.length, "thing")} of the file not compared</strong>
          <ul className="file-columns">
            {report.notes.map((n, i) => (
              <li key={i}>
                {n.line > 0 && <span className="text-quiet">line {n.line}: </span>}
                {n.text}
              </li>
            ))}
          </ul>
        </wa-callout>
      )}
    </div>
  );
}
