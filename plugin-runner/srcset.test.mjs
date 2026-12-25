import test from 'node:test';
import assert from 'node:assert/strict';
import { parseSrcset, parseSrcsetCandidates, firstSrcsetUrl } from './srcset.mjs';

test('basic width descriptors sorted largest first', () => {
  assert.deepEqual(parseSrcset('/small.jpg 400w, /big.jpg 1200w'), ['/big.jpg', '/small.jpg']);
  assert.equal(firstSrcsetUrl('/a.jpg 1x, /b.jpg 2x'), '/b.jpg');
});

test('comma inside data URL does not split candidate', () => {
  const data = 'data:image/png;base64,iVBORw0KGgo=';
  assert.deepEqual(parseSrcset(`${data} 1x, /real.jpg 2x`), ['/real.jpg', data]);
  assert.deepEqual(parseSrcset(`${data}, /real.jpg`), [data, '/real.jpg']);
});

test('URL ending in comma has no descriptors', () => {
  // Parser preserves order; sorting is parseSrcset's job.
  assert.deepEqual(parseSrcsetCandidates('/a.jpg, /b.jpg 800w'), [
    { url: '/a.jpg', width: 0, height: 0, density: 0 },
    { url: '/b.jpg', width: 800, height: 0, density: 0 },
  ]);
});

test('invalid descriptors drop the candidate', () => {
  assert.deepEqual(parseSrcset('/a.jpg 0w, /b.jpg -1x, /c.jpg 100q, /d.jpg 100w 2x, /e.jpg 100h, /f.jpg 100w 200w, /ok.jpg 600w'), ['/ok.jpg']);
});

test('height descriptor requires width and is kept', () => {
  assert.deepEqual(parseSrcsetCandidates('/a.jpg 800w 600h'), [
    { url: '/a.jpg', width: 800, height: 600, density: 0 },
  ]);
});

test('extra commas and whitespace are skipped', () => {
  assert.deepEqual(parseSrcset('  , , /a.jpg   400w ,, /b.jpg 800w , '), ['/b.jpg', '/a.jpg']);
  assert.deepEqual(parseSrcset(''), []);
  assert.equal(firstSrcsetUrl(''), '');
});
