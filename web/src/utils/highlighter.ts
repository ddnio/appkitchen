import type { HighlighterCore } from "shiki/core";

export type SupportedCodeLang =
  | "tsx"
  | "typescript"
  | "javascript"
  | "css"
  | "json"
  | "html";

const THEME_NAME = "github-dark-default";

let highlighterPromise: Promise<HighlighterCore> | null = null;

/**
 * Lazily loads a minimal Shiki highlighter using the pure-JS regex engine
 * with tsx / typescript / javascript / css / json / html grammars and the github-dark-default theme.
 * Dynamically imported on demand so the homepage bundle stays fast.
 */
export function getCodeHighlighter(): Promise<HighlighterCore> {
  if (!highlighterPromise) {
    highlighterPromise = (async () => {
      const [
        { createHighlighterCore },
        { createJavaScriptRegexEngine },
        htmlLang,
        cssLang,
        jsLang,
        tsLang,
        tsxLang,
        jsonLang,
        darkTheme,
      ] = await Promise.all([
        import("shiki/core"),
        import("shiki/engine/javascript"),
        import("@shikijs/langs/html"),
        import("@shikijs/langs/css"),
        import("@shikijs/langs/javascript"),
        import("@shikijs/langs/typescript"),
        import("@shikijs/langs/tsx"),
        import("@shikijs/langs/json"),
        import("@shikijs/themes/github-dark-default"),
      ]);

      return createHighlighterCore({
        themes: [darkTheme.default],
        langs: [
          htmlLang.default,
          cssLang.default,
          jsLang.default,
          tsLang.default,
          tsxLang.default,
          jsonLang.default,
        ],
        engine: createJavaScriptRegexEngine(),
      });
    })().catch((err) => {
      highlighterPromise = null;
      throw err;
    });
  }
  return highlighterPromise;
}

export function detectLangFromFile(file?: string): SupportedCodeLang {
  const lower = (file || "").trim().toLowerCase();
  if (lower.endsWith(".tsx") || lower.endsWith(".jsx")) return "tsx";
  if (lower.endsWith(".ts") || lower.endsWith(".mts") || lower.endsWith(".cts")) {
    return "typescript";
  }
  if (lower.endsWith(".js") || lower.endsWith(".mjs") || lower.endsWith(".cjs")) {
    return "javascript";
  }
  if (lower.endsWith(".css")) return "css";
  if (lower.endsWith(".json")) return "json";
  if (lower.endsWith(".html") || lower.endsWith(".htm")) return "html";
  return "html";
}

/**
 * Highlights source code into Shiki HTML containing a `.shiki` `<pre>` node.
 */
export async function highlightCodeToHtml(
  code: string,
  lang: SupportedCodeLang = "html"
): Promise<string> {
  const highlighter = await getCodeHighlighter();
  return highlighter.codeToHtml(code, {
    lang,
    theme: THEME_NAME,
  });
}
