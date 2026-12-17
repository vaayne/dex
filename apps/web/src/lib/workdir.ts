import type { Bot, Session, Workdir } from "../api/generated/types.gen";

// effectiveSessionRunner is the Runner of a session: its own selection, or the Runner of the bot
// workdir when it follows its bot.
export function effectiveSessionRunner(
  session: Pick<Session, "runnerId">,
  bot: Pick<Bot, "workdir">,
): string {
  return session.runnerId || bot.workdir.runnerId || "local";
}

// effectiveSessionCwd is the working directory of a session: its own project, or the workdir path
// of its bot for a session that follows its bot. A session with an explicit Runner keeps its own
// project, even when it names the Runner of the bot workdir.
export function effectiveSessionCwd(
  session: Pick<Session, "cwd" | "runnerId">,
  bot: Pick<Bot, "workdir">,
): string {
  return session.cwd || (session.runnerId ? "" : bot.workdir.path);
}

// workdirSummary names a workdir: its Runner and path, or the Bot workspace when path is empty.
export function workdirSummary(workdir: Workdir, runnerName: string): string {
  return `${runnerName} · ${workdir.path || "Bot workspace"}`;
}

// workdirStartPath is the directory where the workdir browser opens: the saved path on its Runner,
// or the home of another Runner, because a path of one Runner means nothing in another.
export function workdirStartPath(workdir: Workdir, runnerId: string): string {
  return runnerId === workdir.runnerId ? workdir.path : "";
}
