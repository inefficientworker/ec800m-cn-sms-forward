import { build } from 'esbuild';
import { copyFileSync, mkdirSync } from 'node:fs';
import { resolve } from 'node:path';

const distDir = resolve('dist');
mkdirSync(distDir, { recursive: true });

await build({
  entryPoints: ['src/main.ts'],
  bundle: true,
  format: 'esm',
  target: ['es2022'],
  minify: true,
  sourcemap: false,
  outfile: 'dist/app.js',
});

copyFileSync('src/index.html', resolve(distDir, 'index.html'));
copyFileSync('src/styles.css', resolve(distDir, 'styles.css'));
console.log('Built smsback/web/dist successfully.');
