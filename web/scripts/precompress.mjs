// Writes .br and .gz next to every compressible file of the build so the Go
// server can serve them pre-compressed.
import { readdirSync, readFileSync, writeFileSync, statSync } from "node:fs";
import { join } from "node:path";
import { brotliCompressSync, gzipSync, constants } from "node:zlib";

const root = new URL("../../server/webdist/dist/", import.meta.url).pathname;
const exts = /\.(html|js|css|svg|json|txt|webmanifest|map)$/;
let n = 0;
function walk(dir) {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) { walk(p); continue; }
    if (!exts.test(name)) continue;
    const buf = readFileSync(p);
    if (buf.length < 512) continue;
    writeFileSync(p + ".br", brotliCompressSync(buf, { params: { [constants.BROTLI_PARAM_QUALITY]: 11 } }));
    writeFileSync(p + ".gz", gzipSync(buf, { level: 9 }));
    n++;
  }
}
walk(root);
writeFileSync(join(root, ".keep"), "");
console.log(`precompressed ${n} files`);
