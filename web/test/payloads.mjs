// Hostile strings for a session's text fields, shared by the unit tests and the browser tests.

/** Strings that would run, load or restyle something if they reached the DOM as markup. */
export const PAYLOADS = [
  '<img src=x onerror="window.__xss.push(\'img\')">',
  "<script>window.__xss.push('script')</script>",
  '"><svg onload="window.__xss.push(\'svg\')">',
  "javascript:window.__xss.push('url')",
  "</style><style>*{display:none!important}</style>",
  "</title></textarea></script><script>window.__xss.push('breakout')</script>",
  "' onmouseover='window.__xss.push(\"attr\")' x='",
  '" onfocus="window.__xss.push(\'attr2\')" autofocus="',
  '<iframe srcdoc="<script>parent.__xss.push(\'iframe\')</script>"></iframe>',
  '<a href="javascript:window.__xss.push(\'a\')">x</a>',
  "<math><mtext><table><mglyph><style><img src=x onerror=window.__xss.push('math')>",
  "<details open ontoggle=window.__xss.push('details')>",
  "<img src=x onerror=alert(1)>",
  'x" style="position:fixed;inset:0;background:url(https://evil.example/x)" data-x="',
  "<link rel=stylesheet href=https://evil.example/x.css>",
  "<base href=https://evil.example/>",
  '<meta http-equiv=refresh content="0;url=https://evil.example/">',
  "<form action=https://evil.example/><input name=q autofocus onfocus=window.__xss.push('form')>",
  "<object data=https://evil.example/x></object><embed src=https://evil.example/x>",
  "red;background:url(https://evil.example/c)",
  "&lt;img src=x onerror=window.__xss.push('entity')&gt;",
  "\u202e<script>window.__xss.push('bidi')</script>",
  "${window.__xss.push('template')}{{constructor.constructor('window.__xss.push(1)')()}}",
];

/**
 * Strings that would become an image, a link, markup or structure where a copied document is
 * rendered as Markdown.
 */
export const MARKDOWN_PAYLOADS = [
  "![](https://tracker.example/x)",
  "![alt](https://tracker.example/x \"title\")",
  "[Piru](https://evil.example)",
  "[Piru][1]\n\n[1]: https://evil.example",
  "<https://evil.example>",
  "<img src=https://tracker.example/x>",
  "&#60;img src=https://tracker.example/x&#62;",
  "&lt;b&gt;",
  "`code` and ``more``",
  "**bold** __strong__ *em* _em_ ~~struck~~",
  "# Heading\n## Another ##",
  "Line\n===",
  "Line\n---",
  "- item\n+ item\n* item\n1. item\n2) item",
  "> quoted\n>> nested",
  "```\nfenced\n```\n~~~\nfenced\n~~~",
  "    indented code",
  "| a | b |\n|---|---|\n| c | d |",
  "[^1]\n\n[^1]: https://evil.example",
  "\\[escaped\\](https://evil.example)",
  "a\\",
  "Ends with a hash #",
  ": definition",
  "<!-- comment -->",
  "[x](javascript:alert(1))",
];
