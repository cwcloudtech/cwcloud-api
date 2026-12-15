"""Contact form messages: the spam filter doesn't reject a real French Markdown
request any more (entropy on the letters, language probability between 0 and 1),
and a Markdown message is rendered as escaped HTML in the email."""

import random
import string
import unittest

from utils.mail import message_html
from utils.markdown_html import markdown_to_html
from utils.spam import is_message_acceptable

DEMO = ("# Demande de démo cwmerch.tn (Tunisie)\n\nVotre boutique: Nouvelle boutique (création)\n\n"
        "## Courte description du projet\nCeci est un test\n\n## Informations complémentaires\nCeci est un test")
LONG_FR = ("Bonjour, je souhaiterais obtenir un devis pour la refonte de notre site de vente en ligne, actuellement sous "
           "WooCommerce. Nous avons environ trois cents produits et une centaine de commandes par mois. Merci de me recontacter.")


class TestSpam(unittest.TestCase):
    def test_real_messages_are_accepted(self):
        for message in (DEMO, LONG_FR, "Hello, we would like a quote to rebuild our online shop, thanks!", "Bonjour, un devis svp"):
            self.assertTrue(is_message_acceptable(message)[0], message)

    def test_random_letters_and_other_languages_are_refused(self):
        generator = random.Random(3)
        for _ in range(50):
            message = " ".join("".join(generator.choice(string.ascii_lowercase) for _ in range(generator.randint(3, 9))) for _ in range(30))
            self.assertFalse(is_message_acceptable(message)[0], message)
        self.assertEqual(is_message_acceptable("Здравствуйте, хочу купить ваш сайт и продвижение"), (False, "lang_not_allowed"))


class TestMarkdownHtml(unittest.TestCase):
    def test_the_demo_request(self):
        html = markdown_to_html(DEMO)
        self.assertIn("<h1>Demande de démo cwmerch.tn (Tunisie)</h1>", html)
        self.assertIn("<h2>Courte description du projet</h2>", html)
        self.assertIn("<p>Votre boutique: Nouvelle boutique (création)</p>", html)

    def test_inline_lists_tables_and_line_breaks(self):
        html = markdown_to_html("un **gras** et _italique_ `code`\nligne 2 [lien](https://x.tn)\n\n- a\n- b\n\n1. c\n\n| x | y |\n| --- | --- |\n| 1 | 2 |")
        self.assertIn("<p>un <strong>gras</strong> et <em>italique</em> <code>code</code><br />ligne 2 <a href=\"https://x.tn\">lien</a></p>", html)
        self.assertIn("<ul><li>a</li><li>b</li></ul>", html)
        self.assertIn("<ol><li>c</li></ol>", html)
        self.assertIn("<td>1</td><td>2</td>", html)
        self.assertIn("un_nom_de_variable", markdown_to_html("un_nom_de_variable"))

    def test_no_html_injection(self):
        html = markdown_to_html('<img src=x onerror=alert(1)> [x](javascript:alert(1))\n\n```\n<script>x</script>\n```')
        self.assertNotIn("<img", html)
        self.assertNotIn("<script>", html)
        self.assertNotIn("javascript:", html.replace("&lt;", ""))
        self.assertIn("&lt;script&gt;", html)

    def test_the_email_keeps_an_html_message(self):
        self.assertEqual(message_html("<p>déjà <b>html</b></p>"), "<p>déjà <b>html</b></p>")
        self.assertEqual(message_html("**ok**"), "<p><strong>ok</strong></p>")


if __name__ == '__main__':
    unittest.main()
