// 终端纯辅助函数：URL 识别、命令提取、粘贴归一化、缓冲区快照等。
// 从 Terminal.tsx 抽出，无 React 状态依赖。
import type { Terminal as XTerm, IBufferLine, IBufferRange } from '@xterm/xterm';
import { isDarkTerminalSurface, type TerminalTheme } from './theme.ts';
import { parseCommandInputContext } from './terminalCommandAutocompleteParser.ts';
import { warnDev } from './devLog';
import * as AppGo from '../../wailsjs/go/wailsapp/App.js';

export interface LineSegment {
  y0: number;
  text: string;
  colAt: number[];
  widthAt: number[];
}

export const textDecoder = new TextDecoder();
export const textEncoder = new TextEncoder();
export const DEFAULT_TERMINAL_SHORTCUTS = Object.freeze({
  copy: 'Ctrl+C',
  paste: 'Ctrl+V',
  pasteSelection: 'Ctrl+Shift+V',
  clear: 'Ctrl+L',
  newTab: 'Ctrl+T',
  find: 'Ctrl+F',
  sigint: 'Ctrl+C',
  eof: 'Ctrl+D',
  suspend: 'Ctrl+Z',
  clearLine: 'Ctrl+U',
});

// SearchAddon 只上背景、不改字色。按终端底色选高亮，不按界面 mode。
// 深色终端必须用「够深」的底：偏亮的半透明底会触发 minimumContrastRatio 把白字压成黑字。
export function getTermSearchDecorations(terminalTheme: TerminalTheme) {
  if (!isDarkTerminalSurface(terminalTheme)) {
    return {
      matchBackground: '#fbbf24',
      matchOverviewRuler: '#fbbf24',
      activeMatchBackground: '#ea580c',
      activeMatchColorOverviewRuler: '#ea580c',
    };
  }
  return {
    matchBackground: '#1d4ed8',
    matchOverviewRuler: '#3b82f6',
    activeMatchBackground: '#be123c',
    activeMatchColorOverviewRuler: '#fb7185',
  };
}

export function formatTerminalTimestamp(date = new Date()) {
  const pad = (value: number) => String(value).padStart(2, '0');
  // 固定 [HH:MM:SS]，括号内不加空格，避免 gutter 对齐时看起来「多一格」
  return `[${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}]`;
}

export function getTerminalBufferSnapshotText(term: XTerm | null) {
  if (!term?.buffer?.active) {
    return ''
  }
  const buffer = term.buffer.active
  const totalLines = Math.max(Number(buffer.length) || 0, (Number(buffer.baseY) || 0) + (Number(term.rows) || 0))
  const lines = []
  for (let index = 0; index < totalLines; index += 1) {
    const line = buffer.getLine(index)
    if (!line) {
      continue
    }
    lines.push(line.translateToString(true))
  }
  return lines.join('\n').trim()
}

// 手写 URL 规则（不依赖 addon-web-links）；provider 负责点击，覆盖层负责常驻下划线
// 排除 ; | 等 shell 分隔符，避免 curl ...sh;else 把后续命令粘进链接
// 尾字符排除 ASCII 与全角标点：提示文案里的 `url`、url）： 不留进链接
// 主体同样排除全角标点：不如「https://x/y；后续中文说明」会整段被吞进链接
export const TERMINAL_URL_REGEX = /(https?|HTTPS?):[/]{2}[^\s"'!*(){}|\\^<>`;。，、；：！？（）【】《》「」『』“”‘’]*[^\s"':,.!?{}|\\^~[\]`()<>;。，、；：！？（）【】《》「」『』“”‘’]/;

export function isTerminalHttpUrl(urlString: string) {
  try {
    const url = new URL(urlString);
    const base = url.password && url.username
      ? `${url.protocol}//${url.username}:${url.password}@${url.host}`
      : (url.username
        ? `${url.protocol}//${url.username}@${url.host}`
        : `${url.protocol}//${url.host}`);
    return urlString.toLocaleLowerCase().startsWith(base.toLocaleLowerCase());
  } catch {
    return false;
  }
}

/**
 * 当前正在输入的逻辑行起始（0-based，含上键历史回显 / 多行 wrap）。
 * 该行及之后不识别链接：只有「已经执行过」滚到输出区的内容才可点/高亮。
 */
export function getTerminalInputStartLine(term: XTerm | null) {
  const buf = term?.buffer?.active;
  if (!buf) return Number.POSITIVE_INFINITY;
  let line = (buf.baseY || 0) + (buf.cursorY || 0);
  while (line > 0) {
    const row = buf.getLine(line);
    if (row?.isWrapped) line -= 1;
    else break;
  }
  return line;
}

/**
 * 一行 buffer → 文本 + 每个字符对应的 0-based 列。
 * 宽字符（CJK/emoji 等）占 2 列，不能用字符串下标当列号，否则高亮会整体偏左。
 * 行为对齐 translateToString(true)：跳过 width=0 的占位格，并去掉行尾空白。
 */
export function lineToTextAndCols(line: IBufferLine | undefined) {
  if (!line) return { text: '', colAt: [], widthAt: [] };
  let text = '';
  const colAt = [];
  const widthAt = [];
  const len = line.length;
  let col = 0;
  while (col < len) {
    const cell = line.getCell(col);
    if (!cell) break;
    const w = cell.getWidth();
    if (w === 0) {
      col += 1;
      continue;
    }
    const chars = cell.getChars() || ' ';
    const advance = w > 0 ? w : 1;
    for (let i = 0; i < chars.length; i += 1) {
      text += chars[i];
      colAt.push(col);
      widthAt.push(advance);
    }
    col += advance;
  }
  let end = text.length;
  while (end > 0 && text[end - 1] === ' ') end -= 1;
  return {
    text: text.slice(0, end),
    colAt: colAt.slice(0, end),
    widthAt: widthAt.slice(0, end),
  };
}

/**
 * 取含 bufferLine0 的逻辑行各段（处理 isWrapped 换行 URL）。
 * isWrapped=true 表示本行是上一行的续行。
 */
export function getLogicalLineSegments(term: XTerm, bufferLine0: number): LineSegment[] {
  const buf = term.buffer.active;
  let start = bufferLine0;
  while (start > 0) {
    const line = buf.getLine(start);
    if (!line?.isWrapped) break;
    start -= 1;
  }
  const segs = [];
  let y = start;
  for (;;) {
    const line = buf.getLine(y);
    if (!line) break;
    const mapped = lineToTextAndCols(line);
    segs.push({ y0: y, text: mapped.text, colAt: mapped.colAt, widthAt: mapped.widthAt });
    const next = buf.getLine(y + 1);
    if (!next?.isWrapped) break;
    y += 1;
  }
  return segs;
}

/**
 * joined 串 0-based 下标 → buffer 1-based 列/行。
 * edge='start'：该字符起始列（1-based）；edge='end'：该字符占用的末列（1-based 含），
 * 供下划线绘制 endCol = end.x 使用（与单宽时「末字符 1-based 列」一致，宽字符覆盖两列）。
 */
export function joinedIndexToPos(segs: LineSegment[], index: number, edge: 'start' | 'end' = 'start') {
  if (!segs.length) return { x: 1, y: 1 };
  let rem = index;
  for (const seg of segs) {
    if (rem < seg.text.length) {
      const col0 = seg.colAt[rem] ?? rem;
      const w = seg.widthAt[rem] ?? 1;
      const x = edge === 'end' ? col0 + w : col0 + 1;
      return { x: Math.max(1, x), y: seg.y0 + 1 };
    }
    rem -= seg.text.length;
  }
  const last = segs[segs.length - 1];
  if (!last.text.length) return { x: 1, y: last.y0 + 1 };
  const lastIdx = last.text.length - 1;
  const col0 = last.colAt[lastIdx] ?? lastIdx;
  const w = last.widthAt[lastIdx] ?? 1;
  return { x: Math.max(1, col0 + w), y: last.y0 + 1 };
}

/**
 * 扫描逻辑行（含 wrap）上的 http(s) 链接。
 * 换行 URL 会拼完整再匹配，range 可跨多行。输入逻辑行返回空。
 */
export function findTerminalHttpLinksOnLine(term: XTerm, bufferLineNumber: number) {
  const line0 = bufferLineNumber - 1;
  if (line0 >= getTerminalInputStartLine(term)) return [];
  const segs = getLogicalLineSegments(term, line0);
  if (!segs.length) return [];
  const joined = segs.map((s) => s.text).join('');
  if (!joined) return [];
  const rex = new RegExp(TERMINAL_URL_REGEX.source, (TERMINAL_URL_REGEX.flags || '') + 'g');
  const links: Array<{ text: string; range: IBufferRange }> = [];
  let match: RegExpExecArray | null;
  while ((match = rex.exec(joined))) {
    const value = match[0];
    if (!isTerminalHttpUrl(value)) continue;
    const start = joinedIndexToPos(segs, match.index, 'start');
    const end = joinedIndexToPos(segs, match.index + value.length - 1, 'end');
    links.push({ text: value, range: { start, end } });
  }
  return links;
}

export function isInteractivePromptText(value: unknown) {
  const text = String(value || '').trim()
  if (!text) return false
  // 0) 带 --长选项 的一律是命令行调用，不是交互提问：
  //    `bash reinstall.sh --hostname a --username b --password c --mirror https://…/`
  //    既含 URL 的冒号（命中提问结构）又含 password/username 关键词，会被整条误判成
  //    「等待输入」，历史与 OSC133 落库直接丢弃；交互提问里几乎不会出现 --word。
  if (/(?:^|\s)--[A-Za-z]/.test(text)) return false
  // 1) 英文前缀：choose / select / enter / input / please enter / press enter ...
  if (/^(choose|select|enter|input|please enter|press enter|would you like|do you have|port to use)\b/i.test(text)) return true
  // 2) 中文前缀：含"请"的 + 常见安装脚本裸动词（设置/配置/指定/填写/输入/选择/确认/继续）
  //    注意这些动词作为 shell 命令几乎不存在（命令名都是英文），误伤风险极低。
  if (/^(请设置|请输入|请选择|请确认|请指定|请填写|请提供|是否|是否需要|是否继续|是否确认|按回车|回车确认|请按|设置|配置|指定|填写|输入|选择|确认|继续)/.test(text)) return true
  // 3) 提问结构探测：行内含【中英文冒号/问号】 OR 含【(默认 /（默认】 的默认值括号结构
  //    OR 含【[y/n] / [0] / [Y/N]】 这种方括号选择格式。
  //    这层判断把"用户回答导致行尾不是冒号"的情况也兜住了——只要整行里出现过提问痕迹，就算。
  const hasPromptStructure = /[:?：？]/.test(text)
    || /[（(]默认/.test(text)
    || /\[[yn][^[\]]*\/[^[\]]*[yn]\]/i.test(text)
    || /\[[0-9-][0-9,\- ]*\]/.test(text)
    || /按[^，。：:]*回车|回车[^，。：:]*继续|继续[^，。：:]*执行/.test(text)
  if (hasPromptStructure) {
    // 3.1) 英文关键词：default / leave empty / skip / y/n / yes/no / option / selection / password / username / port ...
    if (/\b(default|leave empty|skip|y\/n|yes\/no|option|selection|password|passwd|username|user|port|host|ip|path|dir|directory)\b/i.test(text)) return true
    // 3.2) 中文关键词：默认 / 留空 / 跳过 / 可选 / 选项 / 是 / 否 / 回车 / 确认 / 取消
    //        + 安装脚本高频词：用户名 / 密码 / 口令 / 账号 / SSH / 端口 / 安全入口 / 面板
    //        + 路径类：路径 / 目录 / 数据目录 / 安装路径 / 监听地址 / 主机
    if (/(默认|留空|跳过|可选|选项|是\/否|回车|确认|取消|可直接回车|按回车继续|回车确认|用户名|密码|口令|账号|端口|SSH|安全入口|面板|入口|监听|路径|目录|数据目录|安装路径|主机|地址|版本号|是否|继续执行|是否确认)/.test(text)) return true
  }
  // 4) 兜底：行尾就是【冒号/问号 (+ 可选数字)】，典型的"等待输入光标前最后一个字符"形式
  //    即便没命中关键词，这种格式也极大概率是交互提示，保留旧行为。
  if (/[:?：？]\s*(?:\d+)?\s*$/.test(text)) return true
  // 5) 兜底方括号选择格式行尾：[y/n] / [0] / [1-23] ...
  return /\[[yn0-9/-]+\]:?\s*(?:\d+)?\s*$/i.test(text)
}

// 从 xterm 可见缓冲区的"当前命令行"剥离提示符，返回真正执行的命令。
// 兼容：
//   - Linux user@host:path$ / # / %
//   - fish 默认 user@host path> （结尾是 > 而不是 #$%）
//   - PowerShell "PS C:\path>" 与 Windows CMD "C:\path>"
//   - Starship/oh-my-posh 等自定义 prompt 的 Unicode 符号（❯ ➜ › » λ ƒ ψ）
//   - Python/Node 等 REPL 的 >>> / ...
// 用行首锚定的提示符结构匹配（非贪婪），只消费"提示符"本身、保留命令文本，
// 避免命令内部含 $/#（如 echo $HOME、含 # 注释）被误切。
export const SHELL_PROMPT_PREFIX_PATTERNS = [
  /^[\w.-]+@[\w.-]+:[^\n]*?[#$%]\s*/,    // user@host:path$ cmd
  /^\[[^\]]+\][#$%]\s*/,                 // [user@host dir]$ cmd
  // fish 默认提示符：`user@host ~> cmd` / `user@host /deep/path> cmd`。
  // 没有冒号、提示符结尾是 >，前两条都命中不了；不单独列出来的话整行（含提示符）
  // 会被当成命令写进历史，Run Again 再把提示符当命令发给 shell（issue #423）。
  //
  // 必须排在下面的 `[#$%]` 通用形态之前（否则 `~> echo $HOME` 会先被通用形态
  // 命中最靠后的 `$`，命令被切成 `HOME`），但必须带上前瞻 `(?![^>]*[#$%])`：
  // 只认「第一个 > 之前没有 #$%」的行，否则 zsh 的 `%`、fish root 的 `#`、
  // bash 的 `$` 这类提示符 + 带重定向的命令（`ls > out`）会被这条规则先吃掉。
  // 非贪婪 `>` 保证命令内的重定向（`ls > out`）留在命令侧；`\s*` 让空提示符剥离成空。
  /^(?![^>]*[#$%])[\w.-]+@[\w.-]+\s+[^\n]*?>\s*/,
  /^[\w.-]+@[\w.-]+\s+[^\n]*?[#$%]\s*/,  // root@host ~]# cmd
  // 无 user@ 的 hostname:path 提示符：Alpine/BusyBox 默认 `localhost:~# cmd`、
  // `localhost:/etc$ cmd`。冒号后必须是 ~ 或单个 /，排除 URL（`http://x/#y`）
  // 与 `nginx: worker#1` 之类普通输出；非贪婪 + 紧跟提示符字符，命令内 `#` 不受影响。
  /^[\w.-]+:(?:~|\/(?!\/))[^\n]*?[#$%]\s*/,
  // 路径式提示符（无主机名）：`~ # cmd`、`/root # cmd`、`./src $ cmd`。
  // 多行提示符的最后一行、以及 PS1 只写路径的 shell（zsh `%~ %#`、busybox）都是这种形态。
  // 必须以 ~ / . 或绝对路径开头，避免把 `make # 注释` 之类的正常命令当提示符切掉。
  /^(?:~|\/(?!\/)|\.{1,2}\/)[\w.@/-]*\s*[#$%]\s*/,
  /^[#$%]\s+/,                            // 极简：单独的 $/#/% 起命令
  // Windows：兼容 "PS C:\path>" 与裸 "C:\path>"，盘符/路径后以 > 结尾。
  // 行首可选 PS，后跟 X:\... 路径，再 > 与空格（空格可选，空提示符也匹配）。
  /^(?:PS\s+)?[A-Za-z]:[\\/][^\n]*?>\s*/,
  // 自定义 Unicode 符号提示符：可能重复（如 ❯❯）或带颜色，后接空格再接命令。
  // 符号取自常见自定义 prompt：❯ ➜ › » λ ƒ ψ 等。
  /^[❯➜›»λƒψ▶▷]+[=>]?\s+/,
  // REPL 提示符：Python/Node 等的 >>> 与续行 ...
  /^(?:>>>|\.\.\.)\s+/,
]
export function extractCommandFromBufferLine(line: string) {
  if (!line) return ''
  let t = String(line)
  // 提示符可能叠加（`➜  ~ # cmd`、`(venv) user@host:~$ cmd`）：重复剥离直到不再变化，
  // 否则只剥掉外层装饰字形，路径式提示符 `~ #` 会残留在历史里。
  for (let pass = 0; pass < 3; pass += 1) {
    let matched = false
    for (const re of SHELL_PROMPT_PREFIX_PATTERNS) {
      const m = t.match(re)
      if (m && m[0].length > 0) {
        t = t.slice(m[0].length)
        matched = true
        break
      }
    }
    if (!matched) break
  }
  return t.trim()
}

if (import.meta.env.DEV) {
  console.assert(extractCommandFromBufferLine('root@host:~$ ls') === 'ls', 'bash 提示符应剥离');
  console.assert(extractCommandFromBufferLine('❯ ls') === 'ls', 'starship 提示符应剥离');
  console.assert(extractCommandFromBufferLine('user@host ~> ls') === 'ls', 'fish 默认提示符应剥离');
  console.assert(extractCommandFromBufferLine('user@host /a/b/c> ls') === 'ls', 'fish 深路径提示符应剥离');
  console.assert(extractCommandFromBufferLine('user@host ~> ls > out.txt') === 'ls > out.txt', '命令内重定向不应被误切');
  console.assert(extractCommandFromBufferLine('user@host ~> echo $HOME') === 'echo $HOME', '命令内的 $ 不应被误切');
  console.assert(extractCommandFromBufferLine('user@host ~> ') === '', '空提示符应剥离成空');
  console.assert(extractCommandFromBufferLine('localhost:~# tail -fn+1 /reinstall.log') === 'tail -fn+1 /reinstall.log', 'Alpine 提示符应剥离');
  console.assert(extractCommandFromBufferLine('localhost:/etc$ ls') === 'ls', 'Alpine 路径提示符应剥离');
  console.assert(extractCommandFromBufferLine('~ #     tail -fn+1 /var/log/syslog') === 'tail -fn+1 /var/log/syslog', '路径式提示符应剥离');
  console.assert(extractCommandFromBufferLine('➜  ~ # tail -f x.log') === 'tail -f x.log', '叠加提示符应逐层剥离');
  console.assert(extractCommandFromBufferLine('make # 注释') === 'make # 注释', '普通命令内的 # 不应被切');
  console.assert(extractCommandFromBufferLine('http://example.com/#anchor') === 'http://example.com/#anchor', 'URL 不应被当成提示符');
  console.assert(extractCommandFromBufferLine('git@github.com Permission denied') === 'git@github.com Permission denied', '非提示符行不应改动');
}

/**
 * PS2 续行提示符行（整行匹配）：shell 显示它表示"正在等下一行输入"，已就绪可立即收行。
 * 覆盖默认形态：
 *   - bash 默认 `> `（heredoc 正文 / 反斜杠续行）
 *   - bash 带提示的续行 `quote> ` `cmd> ` `pipe> `（未闭合引号/管道等）
 *   - zsh 默认 PS2 `%_>`：`pipe>` `then>` `cmdsubst>` 等
 *   - PowerShell `>>>`
 * 只认整行小写词+> 的保守形态；自定义 PS2 不匹配时走门控发送器的超时兜底（与旧行为一致）。
 */
export function isShellContinuationPromptLine(text: string) {
  // 尾部空白已被剥掉（PS2 渲染宽度不定），这里只需整行「可选小写词 + 若干 >」
  const t = String(text || '').replace(/\s+$/g, '')
  return /^[a-z]*>+$/.test(t)
}

if (import.meta.env.DEV) {
  console.assert(isShellContinuationPromptLine('>'), 'bash 默认 PS2 应识别为续行提示符');
  console.assert(isShellContinuationPromptLine('> '), 'PS2 尾空格应识别为续行提示符');
  console.assert(isShellContinuationPromptLine('quote>'), 'bash 引号续行应识别为续行提示符');
  console.assert(isShellContinuationPromptLine('pipe>'), 'zsh 续行应识别为续行提示符');
  console.assert(isShellContinuationPromptLine('>>>'), 'PowerShell 续行应识别为续行提示符');
  console.assert(!isShellContinuationPromptLine('cat > /root/1.txt'), '普通命令行不应误判为续行提示符');
  console.assert(!isShellContinuationPromptLine('</root>'), 'HTML 输出行不应误判为续行提示符');
  console.assert(!isShellContinuationPromptLine('root@host:~#'), 'PS1 提示符不应误判为续行提示符');
  console.assert(!isShellContinuationPromptLine(''), '空行不应误判为续行提示符');
}

/**
 * 宽松提示符识别：**只用于「逐行门控发送」判断上一条命令是否执行完**，
 * 命令块/时间戳等 UI 仍走严格的 isShellPromptLine（避免改变既有分块行为）。
 *
 * 严格版只认 `user@host:path$` 一类，starship / oh-my-posh / powerlevel10k 这类
 * 装饰字形提示符识别不到 → 粘贴多行时每行都要干等 2.5s 超时。这里补两类：
 *   1. 行首（或行尾）是装饰性提示符字形：❯ ➜ › » λ ƒ ψ ▶ ▷ ❱ ❭ ⟩
 *      这些字形几乎不会出现在普通命令输出里，再用行长上限兜住极端情况；
 *   2. 带虚拟环境 / conda 前缀的传统提示符：`(venv) user@host:~$`
 *      （严格版要求行首直接是 user@host，前缀会导致漏判）
 * 宁可漏判（退回 2.5s 超时，与旧行为一致），也不要在命令还在跑时提前放行。
 */
export const LOOSE_PROMPT_GLYPHS = '❯➜›»λƒψ▶▷❱❭⟩';
// 模块级复用：该判定在命令输出期间每个 onWriteParsed 都会跑，避免反复 new RegExp
const LOOSE_PROMPT_HEAD_RE = new RegExp('^[' + LOOSE_PROMPT_GLYPHS + ']', 'u');
const LOOSE_PROMPT_TAIL_RE = new RegExp('(?:^|\\s)[' + LOOSE_PROMPT_GLYPHS + '][=>]?$', 'u');

export function isLooseShellPromptLine(text: string) {
  const t = String(text || '').replace(/[\s\u00a0]+$/g, '')
  if (!t) return false
  // 1) 装饰字形在行首（光标通常就停在这行）：starship `❯ ` / oh-my-posh `λ ` 等
  if (t.length <= 120 && LOOSE_PROMPT_HEAD_RE.test(t)) return true
  // 2) 行尾是装饰字形，且前面是空白或 = >（排除 `f(λ)` `output»` 这类普通输出）
  if (t.length <= 80 && LOOSE_PROMPT_TAIL_RE.test(t)) return true
  // 3) fish 等 `user@host ~>` 形态（不带冒号，严格版漏判）
  //    3a 空提示符：保持旧行为（行尾就是 > # $ %）
  if (/^[\w.-]+@[\w.-]+\s+[^\n]{0,40}[>#$%]\s*$/.test(t)) return true
  //    3b 带命令：`user@host ~> ls` / `user@host /a/b> tail -f`。
  //       要求 `>` 紧邻路径字符（不认 `pkg@1.2.3 -> pkg@1.2.4` 这种箭头输出），
  //       否则逐行门控会在命令还没跑完时提前放行下一行。
  if (t.length <= 200 && /^[\w.-]+@[\w.-]+\s+[^\n]{0,120}[^\s\-=]>\s/.test(t)) return true
  // 4) 带环境前缀的传统提示符：(venv) / (conda) (base) user@host:~$
  if (/^(?:\([^)]{1,32}\)\s*)+[\w.-]+@[\w.-]+:[^\n]*?[#$%]/.test(t)) return true
  // 5) Alpine/BusyBox 默认 hostname:path#（无 user@）
  if (t.length <= 200 && /^[\w.-]+:(?:~|\/(?!\/))[^\n]*?[#$%](?:\s|$)/.test(t)) return true
  // 6) 路径式提示符（无主机名）：`~ # cmd`、`/root # cmd`、`./src $ cmd`
  if (t.length <= 200 && /^(?:~|\/(?!\/)|\.{1,2}\/)[\w.@/-]*\s*[#$%](?:\s|$)/.test(t)) return true
  return false
}

if (import.meta.env.DEV) {
  console.assert(isLooseShellPromptLine('❯ '), 'starship 提示符应识别');
  console.assert(isLooseShellPromptLine('❯ ls -al'), '带命令的 starship 提示符应识别');
  console.assert(isLooseShellPromptLine('➜  ~ '), 'oh-my-zsh 默认提示符应识别');
  console.assert(isLooseShellPromptLine('λ '), 'λ 提示符应识别');
  console.assert(isLooseShellPromptLine('~/proj on  main ❯'), '单行 starship 提示符应识别');
  console.assert(isLooseShellPromptLine('user@host ~>'), 'fish 提示符应识别');
  console.assert(isLooseShellPromptLine('user@host ~> ls'), '带命令的 fish 提示符应识别');
  console.assert(isLooseShellPromptLine('user@host /a/very/deep/path> tail -f x.log'), 'fish 深路径+命令应识别');
  console.assert(!isLooseShellPromptLine('pkg@1.2.3 -> pkg@1.2.4'), '箭头升级日志不应识别为提示符');
  console.assert(!isLooseShellPromptLine('index@2 > total@1'), '带 > 的普通输出不应识别为提示符');
  console.assert(isLooseShellPromptLine('(venv) user@host:~$ ls'), '带虚拟环境前缀的提示符应识别');
  console.assert(isLooseShellPromptLine('localhost:~# tail -f x.log'), 'Alpine 提示符应识别');
  console.assert(isLooseShellPromptLine('~ # tail -f x.log'), '路径式提示符应识别');
  console.assert(!isLooseShellPromptLine('http://example.com/#anchor'), 'URL 不应识别为提示符');
  console.assert(!isInteractivePromptText('bash reinstall.sh ubuntu 26.04 --hostname demo --username root --password example-pass --mirror https://mirrors.example.com/'), '带 --长选项的命令不应判为交互提问');
  console.assert(isInteractivePromptText('请输入面板端口 (默认 8888):'), '交互提问仍应识别');
  console.assert(!isLooseShellPromptLine('123456'), '普通输出不应识别');
  console.assert(!isLooseShellPromptLine('✓ built in 4.90s'), '构建输出不应识别');
  console.assert(!isLooseShellPromptLine('$ hello'), '行首 $ 的普通输出不应识别');
  console.assert(!isLooseShellPromptLine('f(λ)'), '括号内 λ 不应识别');
  console.assert(!isLooseShellPromptLine('output»'), '紧贴文字的 » 不应识别');
  console.assert(!isLooseShellPromptLine('❯ ' + 'x'.repeat(150)), '超长行不应识别');
  console.assert(!isLooseShellPromptLine(''), '空行不应识别');
}

/** 命令块折叠后写回的摘要行（`⋯ 12 lines`），扫描提示符时要排除。 */
export function isCollapseSummaryLine(text: string) {
  return /^⋯\s+\d+\s+lines\s*$/.test(String(text || '').trim())
}

/**
 * 行首是 shell 提示符（后面可跟命令）—— 命令块分块 / 时间戳 / 「命令执行完成」
 * 判定都用它。不能要求「整行以 # 结尾」，否则 `root@host:~# ping` 识别不到。
 */
export function isShellPromptLine(text: string) {
  const t = String(text || '').replace(/\s+$/g, '')
  if (!t || t.length < 2 || isCollapseSummaryLine(t)) return false
  // user@host:path# cmd  /  user@host:path$ cmd
  if (/^[\w.-]+@[\w.-]+:[^\n]*?[#$](?:\s+|$)/.test(t)) return true
  // [user@host dir]$ cmd
  if (/^\[[^\]]+\][#$%](?:\s+|$)/.test(t)) return true
  // root@host ~]# cmd 一类
  if (/^[\w.-]+@[\w.-]+\s+[^\n]*[#$%](?:\s+|$)/.test(t)) return true
  // Alpine/BusyBox 默认 hostname:path# cmd（无 user@）；同 extract 排除 URL 与普通冒号输出
  if (/^[\w.-]+:(?:~|\/(?!\/))[^\n]*?[#$%](?:\s+|$)/.test(t)) return true
  // 路径式提示符（无主机名）：`~ # cmd`、`/root # cmd`、`./src $ cmd`
  if (/^(?:~|\/(?!\/)|\.{1,2}\/)[\w.@/-]*\s*[#$%](?:\s+|$)/.test(t)) return true
  // fish 默认提示符 `user@host ~> cmd` / `user@host /a/b> cmd`：`>` 紧邻路径字符，
  // 不认 `pkg@1.2.3 -> pkg@1.2.4` 这类箭头输出，避免把普通输出当成命令块起点
  if (/^[\w.-]+@[\w.-]+\s+[^\n]*[^\s\-=]>(?:\s+|$)/.test(t)) return true
  // Windows 本机终端：PowerShell "PS C:\path> cmd" / CMD "C:\path> cmd"。
  // 不识别时多行粘贴/命令输入栏的逐行门控只能干等 2.5s 超时（每行一次）。
  if (/^(?:PS\s+)?[A-Za-z]:[\\/][^\n]*?>(?:\s|$)/.test(t)) return true
  // 极简：以 #/$ 单独起命令（少见）
  if (/^[#$]\s+\S/.test(t)) return true
  return false
}

if (import.meta.env.DEV) {
  console.assert(isShellPromptLine('root@host:~# ping'), 'bash root 提示符应识别')
  console.assert(isShellPromptLine('root@host:~$ ls'), 'bash 普通提示符应识别')
  console.assert(isShellPromptLine('user@host ~]# ls'), 'root@host ~]# 形态应识别')
  console.assert(isShellPromptLine('user@host ~>'), 'fish 空提示符应识别')
  console.assert(isShellPromptLine('user@host ~> ls'), 'fish 带命令提示符应识别')
  console.assert(isShellPromptLine('user@host /a/b/c> ls'), 'fish 深路径提示符应识别')
  console.assert(isShellPromptLine('localhost:~# tail -f x.log'), 'Alpine 提示符应识别')
  console.assert(isShellPromptLine('~ # tail -f x.log'), '路径式提示符应识别')
  console.assert(!isShellPromptLine('~'), '单独波浪号不应识别为路径式提示符')
  console.assert(!isShellPromptLine('http://example.com/#anchor'), 'URL 不应识别为提示符')
  console.assert(isShellPromptLine('PS C:\\Users\\me> dir'), 'PowerShell 提示符应识别')
  console.assert(!isShellPromptLine('total 24'), '普通输出不应识别')
  console.assert(!isShellPromptLine('pkg@1.2.3 -> pkg@1.2.4'), '箭头升级日志不应识别为提示符')
  console.assert(!isShellPromptLine('index@2 > total@1'), '带 > 的普通输出不应识别为提示符')
  console.assert(!isShellPromptLine('⋯ 12 lines'), '折叠摘要行不应识别')
  console.assert(!isShellPromptLine('~'), '单独波浪号不应识别')
}

export function splitTrailingIncompleteEscapeSequence(input: string) {
  if (!input) {
    return { complete: '', carry: '' }
  }

  const lastEscapeIndex = input.lastIndexOf('\x1b')
  if (lastEscapeIndex === -1) {
    return { complete: input, carry: '' }
  }

  const suffix = input.slice(lastEscapeIndex)
  if (suffix.length === 1) {
    return { complete: input.slice(0, lastEscapeIndex), carry: suffix }
  }

  if (suffix[1] === '[') {
    for (let index = 2; index < suffix.length; index += 1) {
      const code = suffix.charCodeAt(index)
      if (code >= 0x40 && code <= 0x7E) {
        return { complete: input, carry: '' }
      }
    }
    return { complete: input.slice(0, lastEscapeIndex), carry: suffix }
  }

  if (suffix[1] === ']') {
    for (let index = 2; index < suffix.length; index += 1) {
      if (suffix[index] === '\x07') {
        return { complete: input, carry: '' }
      }
      if (suffix[index] === '\x1b' && index + 1 < suffix.length && suffix[index + 1] === '\\') {
        return { complete: input, carry: '' }
      }
    }
    return { complete: input.slice(0, lastEscapeIndex), carry: suffix }
  }

  return { complete: input, carry: '' }
}

export function getTextareaAutocompletePopupPosition(textarea: HTMLTextAreaElement | null, _popupWidth = 760, _popupHeight = 260) {
  if (!textarea || typeof window === 'undefined' || typeof document === 'undefined') {
    return null
  }

  const style = window.getComputedStyle(textarea)
  const textareaRect = textarea.getBoundingClientRect()
  const selectionStart = textarea.selectionStart ?? textarea.value.length

  const mirror = document.createElement('div')
  const marker = document.createElement('span')
  const mirroredText = textarea.value.slice(0, selectionStart)

  // 镜像属性均为 CSSStyleDeclaration 的字符串字段（Extract 排除 Symbol.iterator 等 symbol 键）
  const mirroredProperties: Array<Extract<keyof CSSStyleDeclaration, string>> = [
    'boxSizing',
    'width',
    'fontFamily',
    'fontSize',
    'fontWeight',
    'fontStyle',
    'letterSpacing',
    'lineHeight',
    'textTransform',
    'textIndent',
    'paddingTop',
    'paddingRight',
    'paddingBottom',
    'paddingLeft',
    'borderTopWidth',
    'borderRightWidth',
    'borderBottomWidth',
    'borderLeftWidth',
    'whiteSpace',
    'wordBreak',
    'overflowWrap',
    'tabSize',
  ]

  mirror.style.position = 'fixed'
  mirror.style.left = '0'
  mirror.style.top = '0'
  mirror.style.visibility = 'hidden'
  mirror.style.pointerEvents = 'none'
  mirror.style.whiteSpace = 'pre-wrap'
  mirror.style.wordBreak = 'break-word'
  mirror.style.overflowWrap = 'break-word'
  mirror.style.overflow = 'hidden'

  mirroredProperties.forEach((property) => {
    (mirror.style as unknown as Record<string, string>)[property] = (style as unknown as Record<string, string>)[property];
  })

  mirror.textContent = mirroredText
  marker.textContent = '\u200b'
  mirror.appendChild(marker)
  document.body.appendChild(mirror)

  const mirrorRect = mirror.getBoundingClientRect()
  const markerRect = marker.getBoundingClientRect()
  const width = Math.min(Math.max(textareaRect.width, 420), window.innerWidth - 16)

  let left = textareaRect.left + (markerRect.left - mirrorRect.left) - textarea.scrollLeft
  const top = textareaRect.bottom + 8
  const maxHeight = Math.max(120, window.innerHeight - top - 8)

  if (left + width > window.innerWidth - 8) {
    left = window.innerWidth - width - 8
  }
  if (left < 8) {
    left = 8
  }

  document.body.removeChild(mirror)

  return {
    left,
    top,
    width,
    maxHeight,
  }
}

export function buildWrappedMultiLineCommand(command: string) {
  const source = String(command ?? '').replace(/\r\n?/g, '\n')
  let marker = '__LUMIN_WRAP_EOF__'
  while (source.includes(marker)) {
    marker += '_X'
  }
  return `bash <<'${marker}'\n${source}\n${marker}\n`
}

export const SCREEN_NON_INTERACTIVE_OPTIONS = new Set(['-ls', '-list', '-wipe', '-v', '-version', '--version', '-help', '--help']);

/** 只识别会进入 GNU screen 界面的命令；查询、后台启动和控制命令保持标准终端行为。 */
export function startsInteractiveScreen(command: string) {
  // ponytail: 仅解析提交行最后一个 shell 段和常用包装器；若要覆盖别名/函数，改由后端上报前台进程。
  const context = parseCommandInputContext(String(command ?? '').trim());
  const tokens = context.tokens.map((token) => token.text.replace(/^['"]|['"]$/g, ''));
  while (tokens.length && /^(?:sudo|env|command|exec)$/i.test(tokens[0])) tokens.shift();
  while (tokens.length && /^[A-Za-z_][A-Za-z0-9_]*=/.test(tokens[0])) tokens.shift();
  const executable = (tokens.shift() || '').replace(/\\/g, '/').split('/').pop()?.toLowerCase();
  if (executable !== 'screen') return false;
  if (tokens.includes('-X') || tokens.some((token) => /^-dm/i.test(token))) return false;
  const lowerOptions = tokens.map((token) => token.toLowerCase());
  if (lowerOptions.some((token) => SCREEN_NON_INTERACTIVE_OPTIONS.has(token))) return false;
  return !lowerOptions.includes('-d') || lowerOptions.some((token) => /^-r+$/.test(token) || token === '-x');
}

if (import.meta.env.DEV) {
  console.assert(startsInteractiveScreen('screen -S demo-session'), 'screen 启动命令识别失败');
  console.assert(startsInteractiveScreen('sudo /usr/bin/screen -r demo-session'), 'screen 恢复命令识别失败');
  console.assert(!startsInteractiveScreen('screen -ls'), 'screen 查询命令不应进入兼容模式');
  console.assert(!startsInteractiveScreen('screen -dmS demo-session command'), 'screen 后台命令不应进入兼容模式');
}

/** 会进入 tmux 交互界面的子命令；查询/控制类命令不算（避免把 tmux ls 当成进入界面）。 */
const TMUX_INTERACTIVE_COMMANDS = new Set([
  '', 'new', 'new-session', 'attach', 'attach-session', 'a', 'at',
  'next', 'next-window', 'previous', 'prev', 'previous-window',
  'switch-client', 'choose-session', 'choose-client', 'choose-tree', 'menu',
]);

/** 识别会进入 tmux 界面的命令；用于在备用屏里继续记录 shell 命令历史。 */
export function startsInteractiveTmux(command: string) {
  const context = parseCommandInputContext(String(command ?? '').trim());
  const tokens = context.tokens.map((token) => token.text.replace(/^['"]|['"]$/g, ''));
  while (tokens.length && /^(?:sudo|env|command|exec)$/i.test(tokens[0])) tokens.shift();
  while (tokens.length && /^[A-Za-z_][A-Za-z0-9_]*=/.test(tokens[0])) tokens.shift();
  const executable = (tokens.shift() || '').replace(/\\/g, '/').split('/').pop()?.toLowerCase();
  if (executable !== 'tmux') return false;
  // 跳过前置全局选项；-L/-S/-f/-c 带一个值（socket/配置/工作目录），值一并跳过
  let i = 0;
  while (i < tokens.length && tokens[i].startsWith('-')) {
    const flag = tokens[i];
    i += 1;
    if (/^-(?:L|S|f|c)$/.test(flag) && i < tokens.length) i += 1;
  }
  return TMUX_INTERACTIVE_COMMANDS.has((tokens[i] || '').toLowerCase());
}

if (import.meta.env.DEV) {
  console.assert(startsInteractiveTmux('tmux'), 'tmux 启动命令识别失败');
  console.assert(startsInteractiveTmux('sudo tmux new -As work'), 'tmux new 识别失败');
  console.assert(startsInteractiveTmux('tmux -L sock attach -t work'), 'tmux attach 识别失败');
  console.assert(!startsInteractiveTmux('tmux ls'), 'tmux 查询命令不应标记');
  console.assert(!startsInteractiveTmux('tmux -V'), 'tmux 版本查询不应标记');
}

/** 粘贴到终端：统一换行并清掉尾部连续回车，避免右键粘贴时直接连发多次执行 */
export function normalizeTerminalPasteText(text: string) {
  return String(text ?? '')
    .replace(/\r\n/g, '\n')
    .replace(/\r/g, '\n')
    .replace(/\n+$/g, '')
    .replace(/\n/g, '\r')
}

/**
 * 粘贴计划：把剪贴板原文归一化成 PTY 输入，并决定哪些行要执行。
 *
 * 对齐主流终端的「换行即发令枪」：粘贴文本里每个换行都会让 shell 执行上一行。
 * 最后一行是否执行，取决于剪贴板原文是否以换行结尾（真实终端里末尾那个 \n
 * 就是最后多按的一次回车）：
 * - 有尾换行：每一行都执行（含最后一行）；
 * - 无尾换行：执行前 N-1 行，最后一行只键入留在提示符，由用户决定是否回车；
 * - 单行：只插入不执行；剪贴板以换行结尾时补一次回车（保持旧的单行语义）。
 * payload 已清掉尾部连续空行，避免一次粘贴连发多个空回车。
 */
export function planTerminalPaste(text: string): {
  /** 归一化后的待写入文本（行分隔为 \r、无尾部回车） */
  payload: string;
  /** 是否包含换行（即多行粘贴） */
  multiline: boolean;
  /** 多行且剪贴板以换行结尾：末行也要执行（全部行都以 \r 提交） */
  executeAll: boolean;
  /** 单行粘贴写入后是否应补一次回车（多行由调用方单独处理，固定为 false） */
  execute: boolean;
} {
  const raw = String(text ?? '');
  const payload = normalizeTerminalPasteText(raw);
  const multiline = payload.includes('\r');
  const trailingNewline = /[\r\n]$/.test(raw);
  return {
    payload,
    multiline,
    executeAll: multiline && trailingNewline,
    execute: payload !== '' && !multiline && trailingNewline,
  };
}

if (import.meta.env.DEV) {
  const multi = planTerminalPaste('echo 123456\n echo 123456\n echo 123456\n');
  console.assert(multi.multiline, '多行应识别为多行粘贴');
  console.assert(multi.payload === 'echo 123456\r echo 123456\r echo 123456', '多行应归一为 \r 分隔并清尾');
  console.assert(multi.executeAll, '多行且带尾换行时末行也要执行');
  const multiNoTail = planTerminalPaste('echo 123456\n echo 123456\n echo 123456');
  console.assert(multiNoTail.multiline && !multiNoTail.executeAll, '多行无尾换行时末行保留待回车');
  const single = planTerminalPaste('ls -al');
  console.assert(!single.multiline && !single.execute, '单行无尾换行只插入不执行');
  console.assert(planTerminalPaste('ls\n').execute, '单行+尾换行应自动执行');
  console.assert(planTerminalPaste('\n').payload === '', '纯空行不应产生输入');
}

/**
 * 远端未开 bracketed paste(2004) 时，多行粘贴/发送的“逐行 + 提示符回归门控”发送器（issue #379）。
 * 一次性灌入多行时，上一行 \r 执行后远端 readline 尚未就绪，紧跟的行首
 * 字符可能被吞(实测丢 1~2 字符；行首补空格可规避，侧面证实)。逐行发送并
 * 等待 ssh-command-finished(提示符回归) 或 ssh-continuation-ready(PS2 续行提示符，
 * 如 heredoc 正文 / 引号续行——此时 shell 已就绪等下一行输入) 事件确认上一行
 * 已被 shell 接收，再发下一行，与远端时序无关，字节零丢失。
 * 内部空行照发裸 \r——heredoc 正文里的空行是有意义的内容，丢弃会损坏落盘文件；
 * 与真实终端无 2004 时的粘贴行为一致（PS1 下的空行也只是多敲一个空回车）。
 * 事件按 getSessionId()/getTerminalId() 返回值双重过滤：前者挡其它服务器会话，
 * 后者挡同一服务器会话的其它终端窗格(它们共享 serverId 但各有唯一的 terminalId)，
 * 避免别人的提示符事件提前放掉本终端的门。
 * 不识别 PS2 时 heredoc 每行只能干等 timeoutMs 超时，表现为内容“一点一点”慢速出现。
 * timeoutMs 兜底防提示符识别失效卡死；
 * send 返回 false(断连等)即中止；返回的 cancel 用于清除未完成链。
 * 可选 pendingTail：队列里各行执行完、提示符回归后，把最后一行只"键入"不回车，
 * 交由用户决定是否执行（Windows Terminal 风格的多行粘贴末行保留）。
 */
export interface GatedLineSenderApi {
  /** 开始发送：lines 逐行执行（各补 \r），pendingTail 最后只键入、不补回车 */
  start: (lines: string[], pendingTail?: string) => void;
  /** 丢弃剩余行（新粘贴 / 组件卸载） */
  cancel: () => void;
  /** 立即把剩余行一次性发完（用户手工输入打断粘贴时用，避免静默丢行） */
  flush: () => void;
}

export function createGatedLineSender(opts: {
  send: (chunk: string) => boolean;
  armCommandFinish: () => void;
  /** 每次收到事件时调用，返回本会话 id；与 detail.sessionId 不符的事件忽略 */
  getSessionId?: () => string;
  /** 返回本终端 id；与 detail.terminalId 不符的事件忽略(同服务器多终端窗格隔离) */
  getTerminalId?: () => string;
  timeoutMs?: number;
}): GatedLineSenderApi {
  const timeoutMs = opts.timeoutMs ?? 2500;
  let queue: string[] = [];
  let pendingTail = '';
  let stopped = false;
  let timer: ReturnType<typeof setTimeout> | null = null;
  let listener: ((e: Event) => void) | null = null;
  const isOwnEvent = (e: Event) => {
    const detail = (e as CustomEvent).detail;
    const sid = opts.getSessionId?.();
    const tid = opts.getTerminalId?.();
    return (sid == null || detail?.sessionId === sid) && (tid == null || detail?.terminalId === tid);
  };
  const releaseGate = () => {
    if (timer !== null) { clearTimeout(timer); timer = null; }
    if (listener !== null) {
      window.removeEventListener('ssh-command-finished', listener);
      window.removeEventListener('ssh-continuation-ready', listener);
      listener = null;
    }
  };
  const cancel = () => {
    stopped = true;
    queue = [];
    pendingTail = '';
    releaseGate();
  };
  const sendNext = () => {
    if (stopped) return;
    releaseGate();
    const line = queue.shift();
    if (line === undefined) {
      // 队列执行完：末行只键入、不补回车，等用户自己按回车（执行权交还用户）
      if (pendingTail !== '') {
        const tail = pendingTail;
        pendingTail = '';
        opts.send(tail);
      }
      return;
    }
    if (!opts.send(line + '\r')) { stopped = true; return; }
    opts.armCommandFinish();
    timer = setTimeout(() => {
      // 超时兜底：提示符没被识别（starship/oh-my-posh 等自定义提示符）才会走到这里，
      // 每行白等 timeoutMs。DEV 下显式告警，便于定位「粘贴一行一行很慢」的问题。
      if (import.meta.env.DEV) warnDev('[Terminal] 提示符未被识别，逐行发送超时放行（自定义提示符？）');
      sendNext();
    }, timeoutMs);
    const onFinished = (e: Event) => {
      if (!isOwnEvent(e)) return;
      releaseGate();
      sendNext();
    };
    listener = onFinished;
    window.addEventListener('ssh-command-finished', onFinished);
    window.addEventListener('ssh-continuation-ready', onFinished);
  };
  const start = (lines: string[], tail = '') => {
    cancel();
    stopped = false;
    // 尾部空行剥掉(等效 normalizeTerminalPasteText 清尾回车，防多敲空回车连发)；
    // 内部空行照发——heredoc 正文里的空行是有意义的内容，丢弃会损坏落盘文件
    let end = lines.length;
    while (end > 0 && lines[end - 1] === '') end -= 1;
    queue = lines.slice(0, end);
    pendingTail = tail;
    sendNext();
  };
  // 立即发完剩余行：真实终端里粘贴的字节本来就已经全部进了 PTY，用户此时输入
  // 只会排在粘贴内容之后。这里把剩余行一次性补发，保证「输入打断粘贴」不丢命令。
  const flush = () => {
    if (!queue.length && pendingTail === '') { releaseGate(); return; }
    const rest = queue;
    const tail = pendingTail;
    queue = [];
    pendingTail = '';
    stopped = true;
    releaseGate();
    let sentSomething = false;
    for (const line of rest) {
      if (!opts.send(line + '\r')) return;
      sentSomething = true;
    }
    if (tail !== '') opts.send(tail);
    // 补发的行同样要等命令完成（文件管理器按需刷新 / 命令块闭合），否则这批命令
    // 的提示符回归事件会因为不在等待态而被丢掉。
    if (sentSomething) opts.armCommandFinish();
  };
  return { start, cancel, flush };
}

/**
 * 读取剪贴板文本：优先走 Wails 原生剪贴板接口，绕开 navigator.clipboard.readText()
 * 在 macOS WKWebView 下弹出的 "Paste" 提示气泡（issue #263）；非 Wails 运行时
 * （浏览器 dev）调用绑定会抛错，此时回退 Clipboard API。
 */
export async function readClipboardText(): Promise<string> {
  try {
    const text = await AppGo.ClipboardGetText();
    if (typeof text === 'string') return text;
  } catch {
    // 非 Wails 环境，回退
  }
  return navigator.clipboard.readText();
}

/**
 * 写入剪贴板：优先 Wails 原生剪贴板接口，绕开 WebView2 下 navigator.clipboard.writeText()
 * 因焦点/权限静默失败导致「点了复制却没内容」；非 Wails 运行时（浏览器 dev）回退 Clipboard API。
 */
export async function writeClipboardText(text: string): Promise<void> {
  try {
    const { ClipboardSetText } = await import('../../wailsjs/runtime/runtime.js');
    await ClipboardSetText(text);
    return;
  } catch {
    // 非 Wails 环境，回退
  }
  await navigator.clipboard.writeText(text);
}

/** 终端控制信号字节（SIGINT/EOF/SIGTSTP/清行），按键热路径复用，避免每次 keydown 分配 */
export const TERMINAL_SIGNAL_BYTES: Record<string, Uint8Array<ArrayBuffer>> = Object.freeze({
  sigint: new Uint8Array([0x03]),     // Ctrl+C (ETX)
  eof: new Uint8Array([0x04]),        // Ctrl+D (EOT)
  suspend: new Uint8Array([0x1a]),    // Ctrl+Z (SUB)
  clearLine: new Uint8Array([0x15]),  // Ctrl+U (NAK)
});

// 命令栏按钮样式辅助函数
export const btnStyle = (color: string) => ({
  border: '1px solid var(--border)',
  background: 'var(--surface-raised)',
  color: color === 'red' ? 'var(--danger)' : 'var(--text-secondary)',
  cursor: 'pointer',
  borderRadius: 'var(--radius-xs)',
  padding: '3px 8px',
});
export const iconBtnStyle = (color: string, background?: string) => ({
  display: 'flex', alignItems: 'center', justifyContent: 'center',
  width: 24, height: 24,
  background: background || 'var(--surface-raised)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-xs)',
  color,
  cursor: 'pointer',
  transition: 'var(--transition-fast)',
});
