/** pieces is text read in pieces of size characters, as a file arrives in chunks, for the parsers' tests. */
export async function* pieces(text: string, size: number): AsyncGenerator<string> {
  for (let i = 0; i < text.length; i += size) {
    yield text.slice(i, i + size);
  }
}
