import { File, FileCode, FileText, Image as ImageIcon, LayoutGrid } from "lucide-react";
import {
  artifactHtmlPattern,
  artifactImagePattern,
  artifactMarkdownPattern,
  artifactTextPattern,
  artifactUiSpecPattern,
} from "../lib/artifact-preview";

export {
  artifactHtmlPattern,
  artifactImagePattern,
  artifactMarkdownPattern,
  artifactTextPattern,
  artifactUiSpecPattern,
};

export function ArtifactIcon({ name, className }: { name: string; className?: string }) {
  if (artifactUiSpecPattern.test(name)) return <LayoutGrid aria-hidden className={className} />;

  if (artifactImagePattern.test(name)) return <ImageIcon aria-hidden className={className} />;

  if (artifactMarkdownPattern.test(name)) return <FileText aria-hidden className={className} />;

  if (artifactTextPattern.test(name) || artifactHtmlPattern.test(name))
    return <FileCode aria-hidden className={className} />;

  return <File aria-hidden className={className} />;
}
