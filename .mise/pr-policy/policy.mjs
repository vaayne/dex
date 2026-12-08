import { execFileSync } from 'node:child_process';

const sections = ['What', 'Why', 'How', 'Test', 'Refs', 'Checklist'];
const conventionalTypes = /^(feat|fix|chore|refactor|style|perf|build|test|revert):/;
const issueRef = /\b(?:Closes|Fixes|Refs) #\d+\b/i;
const noIssue = /\bNo issue:\s+\S/;
const uploadedImage = /!\[[^\]\n]*\]\(<?https:\/\/github\.com\/(?:user-attachments\/assets|[^\s<>()]+\/assets)\/[^\s<>()]+>?(?:[ \t]+"[^"\n]*")?[ \t]*\)/;

function subjectViolations(subject, label) {
  const errors = [];
  if (!/^[a-z][a-z0-9-]*: .+$/.test(subject)) {
    errors.push(`${label} must use <scope>: <description>.`);
  }
  if (conventionalTypes.test(subject)) {
    errors.push(`${label} must use the affected area, not a Conventional Commit type.`);
  }
  if ([...subject].length > 72) errors.push(`${label} must have at most 72 characters.`);
  return errors;
}

function readSections(body) {
  const parts = body.split(/^ {0,3}##[ \t]+([^\n]+)$/m);
  const result = new Map();
  for (let i = 1; i < parts.length; i += 2) {
    const name = parts[i].trim();
    if (!result.has(name)) result.set(name, parts[i + 1].trim());
  }
  return result;
}

function explainsNoScreenshots(test) {
  return test.split(/\n[ \t]*\n/).some((paragraph) => {
    if (!/\bdev:screenshots\b/.test(paragraph) ||
        !/\b(?:skip(?:ped)?|not (?:run|taken|needed|required)|no screenshots|omit(?:ted)?)\b/i.test(paragraph)) {
      return false;
    }
    const text = paragraph.replace(/`[^`\n]*\bdev:screenshots\b[^`\n]*`|\b(?:mise run )?dev:screenshots\b/g, '');
    return /(?:\b(?:because|since|due to)|:)\s+\p{L}/iu.test(text);
  });
}

export function validatePR(pr) {
  const draft = pr.draft ?? pr.isDraft;
  const files = pr.files?.map((file) => typeof file === 'string' ? file : file?.path);
  if (typeof pr.title !== 'string' || (pr.body !== null && typeof pr.body !== 'string') ||
      typeof draft !== 'boolean' || !Array.isArray(files) || files.some((path) => typeof path !== 'string' || !path)) {
    throw new Error('PR metadata must include title, body, draft (or isDraft), and changed file paths.');
  }

  const errors = subjectViolations(pr.title, 'Title');
  const body = (pr.body ?? '').replace(/\r\n/g, '\n').replace(/<!--[\s\S]*?-->/g, '');
  const content = readSections(body);
  for (const name of sections) {
    if (!content.get(name)) errors.push(`Fill in ## ${name}.`);
  }

  const areas = new Set(files.map((path) => path.split('/').slice(0, path.startsWith('apps/') ? 2 : 1).join('/')));
  const needsIssue = files.length > 5 || areas.size >= 3 ||
    files.some((path) => path === 'api/openapi.yaml' || path.startsWith('internal/db/migrations/'));
  const refs = content.get('Refs');
  if (refs && needsIssue && (!issueRef.test(refs) || noIssue.test(refs))) {
    errors.push('This change requires an issue reference in ## Refs (for example, Closes #123). Do not use No issue:.');
  } else if (refs && !issueRef.test(refs) && !noIssue.test(refs)) {
    errors.push('Add an issue reference or No issue: <reason> in ## Refs.');
  }

  const changesUI = files.some((path) => /^apps\/web\/src\/(components|routes)\//.test(path) && !/\.test\.[^/]+$/.test(path));
  if (changesUI && !uploadedImage.test(body) && !explainsNoScreenshots(content.get('Test') ?? '')) {
    errors.push('Attach GitHub screenshots or explain in ## Test why you skipped dev:screenshots.');
  }

  const checklist = content.get('Checklist');
  if (!draft && checklist) {
    const items = [...checklist.matchAll(/^[ \t]*(?:[-*+]|\d+[.)])[ \t]+\[([ xX])\](?:[ \t]|$)/gm)];
    if (items.length === 0 || items.some((item) => item[1] === ' ')) {
      errors.push('Add at least one checklist item and check all checklist items in ## Checklist.');
    }
  }
  return errors;
}

export function validateCommit(message) {
  const subject = message.split(/\r?\n/, 1)[0];
  if (/^(Merge |Revert |fixup! |squash! )/.test(subject)) return [];

  const errors = subjectViolations(subject, 'Subject');
  const trailers = execFileSync('git', ['interpret-trailers', '--parse'], { input: message, encoding: 'utf8' });
  if (/^Signed-off-by:/im.test(trailers)) errors.push('Remove Signed-off-by: trailers.');
  return errors;
}
