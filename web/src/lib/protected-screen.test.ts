import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { protectedScreen } from './protected-screen';

test('a protected app during a session names the app and says control still works', () => {
  const p = protectedScreen({ has_session: true, protected_app: 'com.bank.app' });
  assert.deepEqual(p, {
    label: 'Protected',
    title: 'Protected screen',
    body: 'com.bank.app hides this screen from capture, so it shows black here. Touch and keys still reach the phone.',
  });
});

test('the unnamed fallback reads as a sentence', () => {
  assert.match(protectedScreen({ has_session: true, protected_app: 'An app' })!.body, /^An app hides this screen/);
});

test('nothing to say without a protected app', () => {
  assert.equal(protectedScreen({ has_session: true }), null);
  assert.equal(protectedScreen({ has_session: true, protected_app: '' }), null);
  assert.equal(protectedScreen({ has_session: true, protected_app: '  ' }), null);
  assert.equal(protectedScreen(null), null);
  assert.equal(protectedScreen(undefined), null);
});

test('nothing to say without a session, even with a stale app', () => {
  assert.equal(protectedScreen({ has_session: false, protected_app: 'com.bank.app' }), null);
});

test('the field name matches what the server sends', () => {
  // npm test runs from web/.
  const go = readFileSync(resolve(process.cwd(), '..', 'internal', 'device', 'manager.go'), 'utf8');
  assert.ok(go.includes('json:"protected_app,omitempty"'));
});

test('the fallback label matches the server', () => {
  const go = readFileSync(resolve(process.cwd(), '..', 'internal', 'device', 'protected.go'), 'utf8');
  assert.ok(go.includes('unnamedProtectedApp = "An app"'));
});
