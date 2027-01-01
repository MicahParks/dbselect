import { ENCODINGS, nameOf } from "~/files/model";

/**
 * TEXT_ENCODINGS are the ones a file's text is read in. Latin-1 is not among them: a browser reads it as Windows-1252,
 * which holds every letter it has.
 */
export const TEXT_ENCODINGS = ENCODINGS.filter((e) => e.value !== "iso-8859-1");

/** UnreadableText is a file that is not text in the encoding it was read in. Its rows would hold changed values. */
export class UnreadableText extends Error {
  constructor(encoding: string) {
    const name = nameOf(TEXT_ENCODINGS, encoding);
    super(
      encoding === "utf-8"
        ? "This file isn't in UTF-8, and its letters would change if it were read so. Under Encoding, choose the one it was saved in: often Windows-1252 for a file from Excel or an older program."
        : `This file doesn't read as ${name}: it holds bytes that are no character in it. Under Encoding, choose another.`,
    );
  }
}

/** encodingOf is what a file's first bytes say of its encoding: UTF-16 by its mark or its zero bytes, else UTF-8. */
function encodingOf([first, second]: Uint8Array): string {
  if (second === undefined) {
    return "utf-8";
  }
  if ((first === 0xff && second === 0xfe) || (first !== 0 && second === 0)) {
    return "utf-16le";
  }
  if ((first === 0xfe && second === 0xff) || (first === 0 && second !== 0)) {
    return "utf-16be";
  }
  return "utf-8";
}

/** decoded is a decoder's text, refused where a byte is no character: a browser reads some of those as controls. */
function decoded(decoder: TextDecoder, encoding: string, bytes?: Uint8Array): string {
  let text: string;
  try {
    text = decoder.decode(bytes, { stream: bytes !== undefined });
  } catch {
    throw new UnreadableText(encoding);
  }
  if (encoding.startsWith("windows-") && /[\u0080-\u009f]/.test(text)) {
    throw new UnreadableText(encoding);
  }
  return text;
}

/**
 * decode reads a file as text, a piece at a time and never whole, and tells how many bytes it has read. It fails with
 * UnreadableText at a byte the encoding can't read.
 */
export async function* decode(
  file: Blob,
  encoding: string,
  onRead?: (bytes: number) => void,
): AsyncGenerator<string> {
  const decoder = new TextDecoder(encoding, { fatal: true });
  const reader = file.stream().getReader();
  let read = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) {
        break;
      }
      read += value.byteLength;
      onRead?.(read);
      const text = decoded(decoder, encoding, value);
      if (text !== "") {
        yield text;
      }
    }
    const rest = decoded(decoder, encoding);
    if (rest !== "") {
      yield rest;
    }
  } finally {
    await reader.cancel();
  }
}

/** head is the first bytes of a file as text, whatever of it is unreadable or cut, and the encoding they say. */
export async function head(file: Blob, size: number): Promise<{ text: string; encoding: string }> {
  const bytes = new Uint8Array(await file.slice(0, size).arrayBuffer());
  const encoding = encodingOf(bytes);
  return { text: new TextDecoder(encoding).decode(bytes), encoding };
}
