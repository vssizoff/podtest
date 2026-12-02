const katex = require('katex');
const fs = require('node:fs');
const input = fs.readFileSync(0, 'utf8');
const render = (source, displayMode) => katex.renderToString(source, {
  displayMode, throwOnError: true, strict: 'error', trust: false,
  maxExpand: 100, maxSize: 16, output: 'htmlAndMathml',
});
const forbidden = /\\(?:href|url|html\w*|includegraphics|input|include|write|read|usepackage|openout|def|gdef|edef|xdef|newcommand|renewcommand)\b/;
const mode = process.argv[2];
if (mode !== 'polygon' && forbidden.test(input)) {
  throw new Error('Unsupported TeX command');
}
if (mode === 'latex') {
  process.stdout.write(render(input, true));
} else if (mode === 'polygon') {
  const escape = text => text.replace(/[&<>]/g, char => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;' })[char]);
  const math = /(?<!\\)\$\$([\s\S]+?)\$\$|(?<!\\)\$([^\n$]+)\$|\\\[([\s\S]+?)\\\]|\\\(([^\n]+?)\\\)/g;
  const parts = [];
  let offset = 0;
  for (const match of input.matchAll(math)) {
    parts.push(escape(input.slice(offset, match.index)));
    const formula = match[1] ?? match[2] ?? match[3] ?? match[4];
    try {
      parts.push(forbidden.test(formula) ? escape(match[0]) : render(formula, match[1] !== undefined || match[3] !== undefined));
    } catch {
      parts.push(escape(match[0]));
    }
    offset = match.index + match[0].length;
  }
  parts.push(escape(input.slice(offset)));
  process.stdout.write(`<div style="white-space:pre-wrap">${parts.join('')}</div>`);
} else {
  const entities = {amp: '&', lt: '<', gt: '>', quot: '"', '#39': "'"};
  const decode = (text) => text.replace(/&(amp|lt|gt|quot|#39);/g, (_, name) => entities[name]);
  const tokens = input.split(/(<pre\b[^>]*>[\s\S]*?<\/pre>|<code\b[^>]*>[\s\S]*?<\/code>|<!--[\s\S]*?-->|<[^>]+>)/gi);
  const output = tokens.map((token, index) => index % 2 ? token : token.replace(/(?<!\\)\$\$([^$]+)\$\$|(?<!\\)\$([^\n$]+)\$/g,
    (_, display, inline) => render(decode(display ?? inline), display !== undefined))).join('');
  process.stdout.write(output);
}
