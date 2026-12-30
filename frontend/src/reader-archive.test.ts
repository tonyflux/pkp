import { describe, expect, it, vi, afterEach } from "vitest";
import { BlobWriter, TextReader, Uint8ArrayReader, ZipWriter } from "@zip.js/zip.js";
import { DocumentArchive, readBounded, resolvePart } from "./consumption";

afterEach(() => vi.unstubAllGlobals());
describe("document package boundaries", () => {
  it("resolves encoded chapter-relative assets without escaping the package", () => {
    expect(resolvePart("OPS/chapters/a.xhtml", "../images/a%20b.png")).toBe("OPS/images/a b.png");
    for (const path of ["../../../secret", "%2f%2fevil.test/a", "https://evil.test/a", "data:text/html,x", "..%5csecret"]) expect(resolvePart("OPS/a.xhtml", path)).toBeNull();
  });
  it("cancels bodies that exceed the limit even without a Content-Length", async () => {
    let cancelled = false;
    vi.stubGlobal("fetch", vi.fn(async () => new Response(new ReadableStream({
      start(c) { c.enqueue(new Uint8Array(9)); }, cancel() { cancelled = true; },
    }))));
    await expect(readBounded("http://local/file", 8)).rejects.toThrow();
    expect(cancelled).toBe(true);
  });
  it.each(["", "2", "4", "6"])('delivers only the decoded bytes to a worker for Content-Length "%s"', async length => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response(new ReadableStream({ start(c) {
      c.enqueue(Uint8Array.of(1));
      c.enqueue(Uint8Array.of(2, 3, 4));
      c.close();
    } }), { headers: { "Content-Length": length } })));
    const bytes = await readBounded("http://local/asset", 6);
    expect(new Uint8Array(bytes.buffer)).toEqual(Uint8Array.of(1, 2, 3, 4));
  });

  it("does not expose the unrelated prefix or suffix of a single view", async () => {
    const data = Uint8Array.of(7, 1, 2, 3, 8);
    vi.stubGlobal("fetch", vi.fn(async () => new Response(new ReadableStream({ start(c) {
      c.enqueue(data.subarray(1, 4));
      c.close();
    } }))));
    const bytes = await readBounded("http://local/asset", 3);
    expect(new Uint8Array(bytes.buffer)).toEqual(Uint8Array.of(1, 2, 3));
  });

  it("keeps shared artwork alive when a previous page finishes late and releases it on the last close", async () => {
    const writer = new ZipWriter(new BlobWriter(), { useWebWorkers: false });
    await writer.add("art.png", new Uint8ArrayReader(Uint8Array.of(137, 80, 78, 71, 13, 10, 26, 10)));
    const data = await (await writer.close()).arrayBuffer();
    vi.stubGlobal("fetch", vi.fn(async () => new Response(data)));
    const revoke = vi.fn();
    let seq = 0;
    vi.stubGlobal("URL", class extends URL {
      static createObjectURL = () => `blob:cover-${++seq}`;
      static revokeObjectURL = revoke;
    });
    const archive = await DocumentArchive.open("http://local/book");
    const [first, next] = await Promise.all([archive.image("art.png"), archive.image("art.png")]);
    expect(first.url).toBe(next.url);
    first.release();
    first.release();
    expect(revoke).not.toHaveBeenCalled();
    next.release();
    expect(revoke).toHaveBeenCalledWith(first.url);
    const reopened = await archive.image("art.png");
    expect(reopened.url).not.toBe(first.url);
    await archive.close();
    reopened.release();
    expect(revoke.mock.calls).toEqual([[first.url], [reopened.url]]);
  });

  it("reads chapter bytes with Range without fetching the entire ZIP", async () => {
    const writer = new ZipWriter(new BlobWriter(), { useWebWorkers: false });
    await writer.add("OPS/chapter.xhtml", new TextReader("<p>Hello</p>"));
    const blob = await writer.close();
    const data = new Uint8Array(await blob.arrayBuffer());
    const ranges: string[] = [];
    vi.stubGlobal("fetch", vi.fn(async (_url: string, init: RequestInit) => {
      const range = (init.headers as Record<string,string>).Range;
      ranges.push(range);
      const [,a,b] = /^bytes=(\d+)-(\d+)$/.exec(range)!;
      const start = Number(a), end = Number(b);
      return new Response(data.slice(start,end+1), {status:206, headers:{"Content-Range":`bytes ${start}-${end}/${data.length}`}});
    }));
    const archive = await DocumentArchive.open("http://local/book");
    expect(await archive.text("OPS/chapter.xhtml")).toBe("<p>Hello</p>");
    await archive.close();
    expect(ranges.every(r => /^bytes=\d+-\d+$/.test(r))).toBe(true);
    await expect(archive.text("OPS/chapter.xhtml")).rejects.toMatchObject({name:"AbortError"});
  });
});
