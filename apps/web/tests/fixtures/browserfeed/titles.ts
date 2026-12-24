export function pageTitle(page: number) {
  return ["First poll page", "Next poll page"][page - 1] || "Another poll page";
}
