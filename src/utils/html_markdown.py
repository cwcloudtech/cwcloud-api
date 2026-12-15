"""Turns an HTML message (i.e. the body of a contact form sent by a website) into
Markdown, with the standard library only: paragraphs, line breaks, headings, bold,
italic, links, images, lists, quotes, code and tables. Unknown tags keep their
text; scripts, styles and comments are dropped. A text which isn't HTML is
returned as it is."""

import re
from html import unescape
from html.parser import HTMLParser

_HTML_TAG = re.compile(r"<\s*/?\s*(p|br|div|span|a|b|strong|i|em|u|ul|ol|li|h[1-6]|table|tr|td|th|img|blockquote|pre|code|hr|html|body|font|center|section|article)\b[^>]*>", re.IGNORECASE)
_HEADING = re.compile(r"h[1-6]")
_BLOCKS = {"p", "div", "section", "article", "header", "footer", "center", "table", "form", "address", "main", "nav", "aside", "figure"}
_SKIPPED = {"script", "style", "head", "title", "noscript", "template", "svg", "iframe", "object"}


def is_html(text):
    return isinstance(text, str) and _HTML_TAG.search(text) is not None


class _MarkdownParser(HTMLParser):
    def __init__(self):
        super().__init__(convert_charrefs = True)
        self.out = []
        self.skip = 0
        self.lists = []
        self.links = []
        self.pre = 0
        self.cells = None
        self.rows = 0

    def _write(self, text):
        self.out.append(text)

    def handle_starttag(self, tag, attrs):
        attrs = dict(attrs)
        if tag in _SKIPPED:
            self.skip += 1
            return
        if self.skip:
            return
        if tag in _BLOCKS:
            self._write("\n\n")
            if tag == "table":
                self.rows = 0
        elif tag == "br":
            self._write("\n" if self.pre else "  \n")
        elif tag == "hr":
            self._write("\n\n---\n\n")
        elif _HEADING.fullmatch(tag):
            self._write("\n\n{} ".format("#" * int(tag[1])))
        elif tag in ("b", "strong"):
            self._write("**")
        elif tag in ("i", "em"):
            self._write("_")
        elif tag == "code" and not self.pre:
            self._write("`")
        elif tag == "pre":
            self.pre += 1
            self._write("\n\n```\n")
        elif tag == "blockquote":
            self._write("\n\n> ")
        elif tag in ("ul", "ol"):
            self.lists.append([tag, 0])
            self._write("\n")
        elif tag == "li":
            depth = max(len(self.lists) - 1, 0)
            if self.lists and self.lists[-1][0] == "ol":
                self.lists[-1][1] += 1
                bullet = "{}.".format(self.lists[-1][1])
            else:
                bullet = "-"
            self._write("\n{}{} ".format("  " * depth, bullet))
        elif tag == "a":
            self.links.append(attrs.get("href") or "")
            self._write("[")
        elif tag == "img":
            src = attrs.get("src") or ""
            if src:
                self._write("![{}]({})".format(attrs.get("alt") or "", src))
        elif tag == "tr":
            self.cells = []
        elif tag in ("td", "th") and self.cells is not None:
            self.cells.append(len(self.out))

    def handle_endtag(self, tag):
        if tag in _SKIPPED:
            self.skip = max(self.skip - 1, 0)
            return
        if self.skip:
            return
        if tag in _BLOCKS or tag == "blockquote" or _HEADING.fullmatch(tag):
            self._write("\n\n")
        elif tag in ("b", "strong"):
            self._write("**")
        elif tag in ("i", "em"):
            self._write("_")
        elif tag == "code" and not self.pre:
            self._write("`")
        elif tag == "pre":
            self.pre = max(self.pre - 1, 0)
            self._write("\n```\n\n")
        elif tag in ("ul", "ol"):
            if self.lists:
                self.lists.pop()
            self._write("\n\n")
        elif tag == "a":
            href = self.links.pop() if self.links else ""
            safe = href and not href.strip().lower().startswith(("javascript:", "data:"))
            self._write("]({})".format(href) if safe else "]")
        elif tag == "tr" and self.cells is not None:
            self._end_row()

    def _end_row(self):
        starts = self.cells + [len(self.out)]
        cells = []
        for i in range(len(self.cells)):
            cell = re.sub(r"\s+", " ", "".join(self.out[starts[i]:starts[i + 1]])).strip()
            cells.append(cell.replace("|", "\\|"))
        if self.cells:
            del self.out[starts[0]:]
        self.cells = None
        if cells:
            self._write("\n| {} |".format(" | ".join(cells)))
            if self.rows == 0:
                self._write("\n|{}".format(" --- |" * len(cells)))
            self.rows += 1

    def handle_data(self, data):
        if self.skip:
            return
        self._write(data if self.pre else re.sub(r"\s+", " ", data))


def _tidy(markdown):
    markdown = re.sub(r"\[\s*\]\(([^)]*)\)", r"<\1>", markdown)
    markdown = re.sub(r"\*\*\s*\*\*", "", markdown)
    lines = []
    for line in markdown.split("\n"):
        hard_break = line.endswith("  ") and line.strip()
        line = line if hard_break else line.rstrip()
        if not re.match(r"\s+([-*]|\d+\.) ", line):
            line = line.lstrip(" ")
        lines.append(line)
    return re.sub(r"\n{3,}", "\n\n", "\n".join(lines)).strip()


def html_to_markdown(text):
    """The Markdown of an HTML text; any other text unchanged."""
    if not is_html(text):
        return text
    parser = _MarkdownParser()
    try:
        parser.feed(text)
        parser.close()
    except Exception:
        return text
    return _tidy(unescape("".join(parser.out)))
