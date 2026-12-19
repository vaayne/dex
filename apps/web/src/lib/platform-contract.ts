export type NavigationContract = { route: string; overlay?: string; canGoBack: boolean };

export type PlatformFixture = {
  bot: { id: string; name: string };
  session: { id: number; status: string };
  board: { taskKey: string; status: string };
  navigation: NavigationContract;
};

export const actionIDs = {
  openBoard: "navigation.open_board",
  openTask: "navigation.open_task",
  closeOverlay: "navigation.close_overlay",
  back: "navigation.back",
  openURL: "host.open_url",
} as const;

export function parsePlatformFixture(raw: string): PlatformFixture {
  // SAFETY: The fixture is a repository-owned contract validated by the Web and native tests.
  return JSON.parse(raw) as PlatformFixture;
}
