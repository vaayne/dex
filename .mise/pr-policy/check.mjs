import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { validateCommit, validatePR } from './policy.mjs';

const [mode, input = '-', ...extra] = process.argv.slice(2);
const usage = 'Usage: check.mjs pr [<pr-number>|<json-file>|-] or check.mjs commit-msg <message-file>';

function gh(args) {
  return execFileSync('gh', args, { encoding: 'utf8' });
}

function readPR(input) {
  if (!/^[1-9]\d*$/.test(input)) {
    return JSON.parse(readFileSync(input === '-' ? 0 : input, 'utf8'));
  }
  const pr = JSON.parse(gh(['pr', 'view', input, '--json', 'title,body,isDraft,files']));
  // gh pr view can stop at 100 files. Each REST page prints one JSON array of paths.
  if (pr.files.length >= 100) {
    const pages = gh(['api', '--paginate', `repos/{owner}/{repo}/pulls/${input}/files?per_page=100`, '--jq', '[.[].filename] | @json']);
    pr.files = pages.trim().split('\n').flatMap((page) => JSON.parse(page));
    if (pr.files.length >= 3000) {
      throw new Error('GitHub lists at most 3,000 changed files. Split this pull request to check all files.');
    }
  }
  return pr;
}

try {
  if (extra.length || (mode !== 'pr' && mode !== 'commit-msg') || (mode === 'commit-msg' && input === '-')) {
    throw new Error(usage);
  }
  const errors = mode === 'pr' ? validatePR(readPR(input)) : validateCommit(readFileSync(input, 'utf8'));
  if (errors.length) {
    console.error(errors.map((error) => `- ${error}`).join('\n'));
    process.exitCode = 1;
  } else if (mode === 'pr') {
    console.log('PR policy passed.');
  }
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
if (process.exitCode) {
  const template = mode === 'pr' ? '.github/pull_request_template.md and ' : '';
  console.error(`See ${template}.agents/rules/workflow.md.`);
}
