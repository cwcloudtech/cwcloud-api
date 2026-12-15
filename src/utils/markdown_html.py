"""Renders a Markdown message (i.e. sent through a contact form) as HTML for the
emails, with the standard library only: headings, paragraphs and line breaks,
bold, italic, inline code and code blocks, links (http, https and mailto only),
lists, quotes, horizontal rules and tables. The text is escaped first, so a
message can't inject any HTML of its own."""

import re
from html import escape

_LINK = re.compile(r"\[([^\]]+)\]\(((?:[^()\s]|\([^()\s]*\))+)\)")
_AUTOLINK = re.compile(r"&lt;((?:https?://|mailto:)[^\s&]+)&gt;")
_SAFE_URL = re.compile(r"^(https?://|mailto:)", re.IGNORECASE)
_HEADING = re.compile(r"^(#{1,6})\s+(.*?)\s*#*\s*$")
_ULIST = re.compile(r"^\s*[-*+]\s+(.*)$")
_OLIST = re.compile(r"^\s*\d+[.)]\s+(.*)$")
_HR = re.compile(r"^\s*([-*_])(\s*\1){2,}\s*$")
_TABLE_SEP = re.compile(r"^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?\s*$")


def _inline(text):
    codes = []

    def keep_code(match):
        codes.append("<code>{}</code>".format(match.group(1)))
        return "\x00{}\x00".format(len(codes) - 1)

    html = escape(text, quote = True)
    html = re.sub(r"`([^`]+)`", keep_code, html)

    def link(match):
        label, url = match.group(1), match.group(2)
        if not _SAFE_URL.match(url):
            return label
        return '<a href="{}">{}</a>'.format(url, label)

    html = _LINK.sub(link, html)
    html = _AUTOLINK.sub(lambda m: '<a href="{0}">{0}</a>'.format(m.group(1)), html)
    html = re.sub(r"\*\*(.+?)\*\*|__(.+?)__", lambda m: "<strong>{}</strong>".format(m.group(1) or m.group(2)), html)
    html = re.sub(r"(?<![\w*])\*(?!\s)(.+?)(?<!\s)\*(?!\w)|(?<![\w_])_(?!\s)(.+?)(?<!\s)_(?![\w])", lambda m: "<em>{}</em>".format(m.group(1) or m.group(2)), html)
    return re.sub(r"\x00(\d+)\x00", lambda m: codes[int(m.group(1))], html)


def _cells(line):
    line = line.strip()
    if line.startswith("|"):
        line = line[1:]
    if line.endswith("|"):
        line = line[:-1]
    return [cell.strip() for cell in re.split(r"(?<!\\)\|", line)]


def markdown_to_html(text):
    """The HTML of a Markdown text (escaped)."""
    lines = str(text or "").replace("\r\n", "\n").replace("\r", "\n").split("\n")
    out = []
    paragraph = []
    i = 0

    def flush():
        if paragraph:
            out.append("<p>{}</p>".format("<br />".join(_inline(line.strip()) for line in paragraph)))
            paragraph.clear()

    while i < len(lines):
        line = lines[i]
        if line.strip().startswith("```"):
            flush()
            code = []
            i += 1
            while i < len(lines) and not lines[i].strip().startswith("```"):
                code.append(lines[i])
                i += 1
            out.append("<pre><code>{}</code></pre>".format(escape("\n".join(code))))
            i += 1
            continue
        if not line.strip():
            flush()
            i += 1
            continue
        heading = _HEADING.match(line)
        if heading:
            flush()
            level = len(heading.group(1))
            out.append("<h{0}>{1}</h{0}>".format(level, _inline(heading.group(2))))
            i += 1
            continue
        if _HR.match(line):
            flush()
            out.append("<hr />")
            i += 1
            continue
        if "|" in line and i + 1 < len(lines) and _TABLE_SEP.match(lines[i + 1]):
            flush()
            head = "".join("<th>{}</th>".format(_inline(c)) for c in _cells(line))
            rows = []
            i += 2
            while i < len(lines) and "|" in lines[i] and lines[i].strip():
                rows.append("<tr>{}</tr>".format("".join("<td>{}</td>".format(_inline(c)) for c in _cells(lines[i]))))
                i += 1
            out.append("<table><thead><tr>{}</tr></thead><tbody>{}</tbody></table>".format(head, "".join(rows)))
            continue
        if line.lstrip().startswith(">"):
            flush()
            quote = []
            while i < len(lines) and lines[i].lstrip().startswith(">"):
                quote.append(lines[i].lstrip()[1:].lstrip())
                i += 1
            out.append("<blockquote>{}</blockquote>".format(markdown_to_html("\n".join(quote))))
            continue
        for pattern, tag in ((_ULIST, "ul"), (_OLIST, "ol")):
            if pattern.match(line):
                flush()
                items = []
                while i < len(lines) and pattern.match(lines[i]):
                    items.append("<li>{}</li>".format(_inline(pattern.match(lines[i]).group(1))))
                    i += 1
                out.append("<{0}>{1}</{0}>".format(tag, "".join(items)))
                break
        else:
            paragraph.append(line)
            i += 1
    flush()
    return "\n".join(out)
