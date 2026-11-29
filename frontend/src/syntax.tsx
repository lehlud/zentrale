import { Fragment, lazy, Suspense, type ReactNode } from "react";

export type SyntaxToken = { text: string; className?: string };

export type DiffSourceLine = {
  kind: string;
  text: string;
  oldLine?: number;
  newLine?: number;
};

function loadHighlighter() {
  return import("./syntax-highlight").catch(() => {
    window.dispatchEvent(new Event("zentrale:asset-load-error"));
    return null;
  });
}

const HighlightedSource = lazy(async () => ({
  default: (await loadHighlighter())?.HighlightedSource ?? PlainSource,
}));

const HighlightedDiff = lazy(async () => ({
  default: (await loadHighlighter())?.HighlightedDiff ?? PlainDiff,
}));

function PlainSource({ text }: { text: string }) {
  return text;
}

function PlainDiff({ children }: { children: () => ReactNode }) {
  return children();
}

export function SyntaxTokens({ tokens }: { tokens: SyntaxToken[] }) {
  return tokens.map((token, index) =>
    token.className ? (
      <span key={index} className={token.className}>
        {token.text}
      </span>
    ) : (
      <Fragment key={index}>{token.text}</Fragment>
    ),
  );
}

// Code remains readable while the optional highlighter loads.
export function SourceCode({
  text,
  language,
  startLine,
}: {
  text: string;
  language: string;
  startLine?: number;
}) {
  return (
    <Suspense fallback={text}>
      <HighlightedSource
        text={text}
        language={language}
        startLine={startLine}
      />
    </Suspense>
  );
}

export function DiffSyntax({
  lines,
  language,
  children,
}: {
  lines: DiffSourceLine[];
  language: string;
  children: (tokens?: SyntaxToken[][]) => ReactNode;
}) {
  return (
    <Suspense fallback={children()}>
      <HighlightedDiff lines={lines} language={language}>
        {children}
      </HighlightedDiff>
    </Suspense>
  );
}
