// Optional regeneration only. In a temporary directory install:
// npm i --no-save esbuild@0.28.2 highlight.js@11.12.0 diff@9.0.0
// Run node <checkout>/scripts/build-editor.cjs from that directory.
const {createRequire} = require('node:module');
const {join} = require('node:path');
const fs = require('node:fs');
const local = createRequire(join(process.cwd(), 'editor.cjs'));
const languages = ['bash','javascript','typescript','json','python','sql','css','xml','yaml','ini','markdown','nginx','powershell','properties'];
const web = join(__dirname, '../internal/ui/web');
const modules = languages.map(name => "hljs.registerLanguage('" + name + "',require('highlight.js/lib/languages/" + name + "'));");
local('esbuild').buildSync({
  stdin: {resolveDir:process.cwd(), contents:[
    "const hljs = require('highlight.js/lib/core');", ...modules,
    "exports.highlight = (text,language) => hljs.highlight(text,{language,ignoreIllegals:true}).value;",
    "exports.diffLines = require('diff').diffLines;"
  ].join('\n')},
  bundle:true, format:'iife', globalName:'EditorTools', minify:true, charset:'ascii',
  outfile:join(web,'editor-tools.min.js')
});
const notices = ['highlight.js','diff'].map(name => {
  const pkg = local('./node_modules/' + name + '/package.json');
  return name + ' ' + pkg.version + '\n' + fs.readFileSync(join('node_modules',name,'LICENSE'),'utf8').trim();
});
fs.writeFileSync(join(web,'editor-tools.LICENSE.txt'),notices.join('\n\n')+'\n');
