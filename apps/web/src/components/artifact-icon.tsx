import { File, FileCode, FileText, Image as ImageIcon, LayoutGrid } from "lucide-react";

export const artifactMarkdownPattern = /\.(md|mdown|markdown)$/i;
export const artifactImagePattern = /\.(png|jpe?g|gif|webp|svg)$/i;
export const artifactUiSpecPattern = /\.ui\.json$/i;
export const artifactTextPattern = /\.(txt|json|csv|log|ya?ml|toml|xml|css|js|ts|tsx|jsx|go|py|sh|sql|rs)$/i;
export const artifactHtmlPattern = /\.html?$/i;

export function ArtifactIcon({ name, className }: { name: string; className?: string }) {
  if (artifactUiSpecPattern.test(name)) return <LayoutGrid aria-hidden className={className} />;

  if (artifactImagePattern.test(name)) return <ImageIcon aria-hidden className={className} />;

  if (artifactMarkdownPattern.test(name)) return <FileText aria-hidden className={className} />;

  if (artifactTextPattern.test(name) || artifactHtmlPattern.test(name))
    return <FileCode aria-hidden className={className} />;

  return <File aria-hidden className={className} />;
}
