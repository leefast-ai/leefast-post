import { copyFileSync, mkdirSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const svgSrc = resolve(root, 'nodes/LeefastPost/leefastPost.svg');
const svgDest = resolve(root, 'dist/nodes/LeefastPost/leefastPost.svg');

mkdirSync(dirname(svgDest), { recursive: true });
copyFileSync(svgSrc, svgDest);
