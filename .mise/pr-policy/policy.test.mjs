import assert from 'node:assert/strict';
import { test } from 'node:test';
import { validateCommit, validatePR } from './policy.mjs';

const body = `## What

Add a check.

## Why

Give contributors feedback.

## How

Run the validator.

## Test

Run the unit tests.

## Refs

Closes #530

## Checklist

- [x] Check the results.
- [X] Update the docs.
`;
const pr = { title: 'ci: Add a check', body, draft: false, files: ['.github/workflows/check.yml'] };
const smallPR = { ...pr, body: body.replace('Closes #530', 'No issue: Update the docs.') };
const ui = { ...pr, files: ['apps/web/src/routes/home.tsx'] };

function rejects(input, pattern) {
  assert.match(validatePR(input).join('\n'), pattern);
}

test('TestUser can use a scoped title of up to 72 characters', () => {
  assert.deepEqual(validatePR(pr), []);
  assert.deepEqual(validatePR({ ...pr, title: 'ci: ' + '🚀'.repeat(68) }), []);
  for (const title of ['CI: Add a check', 'no scope', 'ci: ', 'ci: ' + 'a'.repeat(69)]) {
    rejects({ ...pr, title }, /Title/);
  }
});

test('TestUser cannot use a Conventional Commit type for a title or a commit', () => {
  for (const type of ['feat', 'fix', 'chore', 'refactor', 'style', 'perf', 'build', 'test', 'revert']) {
    const subject = `${type}: Add a check`;
    rejects({ ...pr, title: subject }, /Title/);
    assert.match(validateCommit(subject).join('\n'), /Subject/);
  }
});

test('TestUser must fill all six sections outside comments', () => {
  for (const section of ['What', 'Why', 'How', 'Test', 'Refs', 'Checklist']) {
    rejects({ ...pr, body: body.replace(`## ${section}`, `<!-- ## ${section} -->`) }, new RegExp(`## ${section}`));
    const empty = body.split(/(?=^## )/m).map((part) =>
      part.startsWith(`## ${section}\n`) ? `## ${section}\n\n<!-- Example\ntext -->\n\n` : part
    ).join('');
    rejects({ ...pr, body: empty }, new RegExp(`## ${section}`));
  }
});

test('TestUser must link an issue or give a reason under Refs', () => {
  for (const ref of ['Closes #530', 'fixes #530', 'REFS #530', 'No issue: Small change.']) {
    assert.deepEqual(validatePR({ ...pr, body: body.replace('Closes #530', ref) }), []);
  }
  for (const ref of ['#530', 'No issue: ', 'None <!-- Closes #530 -->']) {
    rejects({ ...pr, body: body.replace('Closes #530', ref) }, /issue reference/);
  }
});

test('TestUser must link an issue for a large PR, three areas, API, or migrations', () => {
  const fiveFiles = Array.from({ length: 5 }, (_, i) => `docs/${i}.md`);
  assert.deepEqual(validatePR({ ...smallPR, files: fiveFiles }), []);
  for (const files of [
    [...fiveFiles, 'docs/extra.md'],
    ['apps/web/README.md', 'apps/native/README.md', 'internal/app/app.go'],
    ['api/openapi.yaml'],
    ['internal/db/migrations/new.sql'],
  ]) {
    rejects({ ...smallPR, files }, /requires an issue reference/);
    assert.deepEqual(validatePR({ ...pr, files }), []);
  }
  rejects({ ...pr, files: ['api/openapi.yaml'], body: body.replace('Closes #530', 'No issue: Small change.\nCloses #530') }, /requires an issue reference/);
});

test('TestUser can attach GitHub screenshots or explain why they skipped them in Test', () => {
  for (const url of ['https://github.com/user-attachments/assets/id', 'https://github.com/vaayne/dex/assets/id']) {
    assert.deepEqual(validatePR({ ...ui, body: `${body}\n![Web view](${url})` }), []);
    rejects({ ...ui, body: `${body}\n[Web view](${url})` }, /screenshots/);
  }
  const reason = 'Skipped `dev:screenshots` because the change only renames a prop.';
  assert.deepEqual(validatePR({ ...ui, body: body.replace('Run the unit tests.', reason) }), []);
  for (const input of [body, `${body}\n${reason}`]) rejects({ ...ui, body: input }, /screenshots/);
  for (const command of ['Run `mise run dev:screenshots`.', 'Skipped `dev:screenshots`.', 'Not run: `mise run dev:screenshots`.']) {
    rejects({ ...ui, body: body.replace('Run the unit tests.', command) }, /screenshots/);
  }
  assert.deepEqual(validatePR({ ...ui, files: [{ path: 'apps/web/src/components/card.test.tsx' }, { path: 'apps/web/src/routes/home.test.tsx' }] }), []);
  rejects({ ...ui, files: ['apps/web/src/components/card.tsx'] }, /screenshots/);
});

test('TestUser must complete the checklist only when ready for review', () => {
  for (const checklist of ['- [ ] Check the results.\n- [X] Update the docs.', 'No items.']) {
    const updated = body.replace(/- \[x\][\s\S]*$/, checklist);
    rejects({ ...pr, body: updated }, /checklist items/i);
    assert.deepEqual(validatePR({ ...pr, body: updated, draft: true }), []);
  }
  rejects({ ...ui, draft: true }, /screenshots/);
});

test('TestUser can commit scoped subjects or Git-generated merges, reverts, and autosquashes', () => {
  for (const message of ['ci: 🚀 Add a check', 'ci: ' + 'a'.repeat(68), 'Merge branch main', 'Revert "ci: Add a check"', 'fixup! ci: Add a check', 'squash! ci: Add a check']) {
    assert.deepEqual(validateCommit(message), []);
  }
  for (const message of ['ci: ', 'Bad subject', 'ci: ' + 'a'.repeat(69)]) {
    assert.match(validateCommit(message).join('\n'), /Subject/);
  }
});

test('TestUser cannot commit a sign-off trailer', () => {
  assert.match(validateCommit('ci: Add a check\n\nExplain the change.\n\nSigned-off-by: V <v@example.test>\n').join('\n'), /Signed-off-by/);
  assert.deepEqual(validateCommit('ci: Add a check\n\nDescribe Signed-off-by: as a term.\n\nRefs: #530\n'), []);
});
