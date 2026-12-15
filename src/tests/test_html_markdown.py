"""HTML messages (i.e. sent by a website's contact form) turned into Markdown."""

import unittest

from utils.html_markdown import html_to_markdown, is_html


class TestHtmlToMarkdown(unittest.TestCase):
    def test_a_plain_text_is_unchanged(self):
        for text in ("Bonjour, 3 < 5 et a > b", "", None, "**déjà** du markdown"):
            self.assertEqual(html_to_markdown(text), text)
            self.assertFalse(is_html(text))

    def test_the_usual_tags(self):
        markdown = html_to_markdown('<h2>Demande</h2><p>Bonjour,<br>un <b>devis</b> pour <a href="https://x.tn">ma boutique</a> <i>svp</i>.</p>'
                                    '<ul><li>un</li><li>deux</li></ul><ol><li>a</li><li>b</li></ol><p>Merci &amp; à bientôt</p>')
        self.assertIn("## Demande", markdown)
        self.assertIn("Bonjour,  \nun **devis** pour [ma boutique](https://x.tn) _svp_.", markdown)
        self.assertIn("- un\n- deux", markdown)
        self.assertIn("1. a\n2. b", markdown)
        self.assertIn("Merci & à bientôt", markdown)

    def test_a_table(self):
        markdown = html_to_markdown("<table><tr><th>Nom</th><th>Tel</th></tr><tr><td>Ada</td><td>+216 1</td></tr></table>")
        self.assertEqual(markdown, "| Nom | Tel |\n| --- | --- |\n| Ada | +216 1 |")

    def test_scripts_styles_and_javascript_links_are_dropped(self):
        markdown = html_to_markdown('<html><head><style>p{color:red}</style><title>t</title></head><body><p>ok <a href="javascript:alert(1)">x</a></p><script>alert(1)</script></body></html>')
        self.assertEqual(markdown, "ok [x]")


if __name__ == '__main__':
    unittest.main()
