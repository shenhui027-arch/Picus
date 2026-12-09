/**
 * Just enough highlighting for the code an operations answer quotes: SQL, PromQL, shell and YAML. It
 * marks comments, strings, numbers and the languages' common words; everything else stays plain.
 */

export type TokenKind = 'keyword' | 'string' | 'number' | 'comment';

export interface Token {
  text: string;
  kind?: TokenKind;
}

const sql = 'select from where and or not in is null as on join left right inner outer full group by order having limit offset insert into values update set delete create alter drop table index view distinct union all case when then else end asc desc like between exists interval with returning primary key';
const promql = 'sum avg min max count rate irate increase delta topk bottomk by without on ignoring group_left group_right offset histogram_quantile quantile_over_time avg_over_time max_over_time min_over_time sum_over_time count_over_time absent label_replace clamp_min clamp_max round time vector scalar';
const shell = 'sudo systemctl journalctl kubectl docker grep awk sed cat tail head less ps top df du free ss netstat ls cd cp mv rm chmod chown curl wget echo export if then else fi for do done while case esac in function return exit';

const words: Record<string, Set<string>> = {
  sql: new Set(sql.split(' ')),
  promql: new Set(promql.split(' ')),
  shell: new Set(shell.split(' ')),
};
const aliases: Record<string, string> = { postgres: 'sql', postgresql: 'sql', mysql: 'sql', bash: 'shell', sh: 'shell', zsh: 'shell', console: 'shell', yaml: 'yaml', yml: 'yaml' };

const source = /(--[^\n]*|#[^\n]*|\/\/[^\n]*)|('(?:[^'\\\n]|\\.)*'|"(?:[^"\\\n]|\\.)*")|(\b\d+(?:\.\d+)?(?:[a-z%]{1,2})?\b)|([A-Za-z_][\w-]*)/g;

/** The tokens of `code` in `language`; an unknown language still gets comments, strings and numbers. */
export function highlight(code: string, language?: string): Token[] {
  const lang = language?.trim().toLowerCase() ?? '';
  const dialect = aliases[lang] ?? lang;
  const keywords = words[dialect];
  const out: Token[] = [];
  let at = 0;
  const push = (text: string, kind?: TokenKind) => {
    if (!text) return;
    const last = out[out.length - 1];
    if (!kind && last && !last.kind) last.text += text;
    else out.push(kind ? { text, kind } : { text });
  };
  const pattern = new RegExp(source.source, 'g');
  for (let match = pattern.exec(code); match; match = pattern.exec(code)) {
    const index = match.index;
    push(code.slice(at, index));
    const [text, comment, string, number, word] = match;
    // `--` starts a comment in SQL only; `#` in shell, YAML and PromQL; `//` nowhere it would be a path.
    if (comment) {
      const sqlComment = comment.startsWith('--') && dialect === 'sql';
      const hashComment = comment.startsWith('#') && dialect !== 'sql' && (index === 0 || /\s/.test(code[index - 1]));
      if (sqlComment || hashComment) push(comment, 'comment');
      else {
        // Not a comment here: leave its first character plain and read the rest again.
        push(comment[0]);
        at = index + 1;
        pattern.lastIndex = at;
        continue;
      }
    } else if (string) push(string, 'string');
    else if (number) push(number, 'number');
    else if (word) push(word, keywords?.has(word.toLowerCase()) || (dialect === 'yaml' && code[index + word.length] === ':') ? 'keyword' : undefined);
    else push(text);
    at = index + text.length;
    pattern.lastIndex = at;
  }
  push(code.slice(at));
  return out;
}
