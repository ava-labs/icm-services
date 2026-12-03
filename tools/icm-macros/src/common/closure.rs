//! Parsing of the `|[each] capture| { body }` closures that `assert` annotations carry.

use std::ops::Range;

use super::comment::CommentType;

/// Whether the closure variable captures a container element or the whole decoded value.
#[derive(Debug, Clone, PartialEq, Default)]
pub enum CaptureType {
    /// `|each var|` — variable is bound to each element inside the decode loop.
    Element,
    /// `|var|` — variable is bound to the whole field or decoded struct.
    #[default]
    Field,
}

#[derive(Debug, Clone, PartialEq)]
pub struct AssertDef {
    pub captured: CaptureType,
    /// Byte ranges within `expr` where the capture variable should be substituted.
    pub var_spans: Vec<Range<usize>>,
    /// Inline comment lines that precede this assertion's expression in the
    /// closure body. Empty when there is no leading comment.
    pub comment: String,
    pub expr: String,
}

/// Validates a capture-variable name: must be non-empty, start with a letter or
/// underscore, and contain only letters, digits, and underscores.
fn validate_capture_name(name: &str) -> eyre::Result<()> {
    if name.is_empty() {
        eyre::bail!(
            "assert closure has an empty capture name; \
             expected `|name| {{ ... }}` or `|each name| {{ ... }}`"
        );
    }
    let mut chars = name.chars();
    let first_ok = chars.next().is_some_and(|c| c.is_alphabetic() || c == '_');
    if !first_ok || !chars.all(|c| c.is_alphanumeric() || c == '_') {
        eyre::bail!(
            "assert capture `{name}` is not a valid identifier; \
             must start with a letter or underscore and contain only \
             letters, digits, and underscores"
        );
    }
    Ok(())
}

/// Visitor for parsing a `|[each] capture| { body }` closure string.
///
/// The annotation comment prefixes have already been stripped by `CommentVisitor`, so
/// `//` and `/* */` encountered here are Solidity comments inside the closure body.
/// Lines before the first expression line are collected as `comment_lines`; all
/// remaining non-empty lines are `expr_lines`.
struct ClosureVisitor<'a> {
    raw: &'a str,
    /// The capture variable name, set by `parse_capture` and used by `push_line`.
    var_name: Option<&'a str>,
    pos: usize,
    comment_tracker: CommentType,
    comment_lines: Vec<&'a str>,
    expr_lines: Vec<&'a str>,
    /// Running byte offset of the next line's start in the eventual `expr_lines.join(" ")`.
    expr_offset: usize,
    /// Byte ranges within `expr_lines.join(" ")` where the capture variable should be
    /// substituted. Populated by `push_line`.
    var_spans: Vec<Range<usize>>,
}

impl<'a> ClosureVisitor<'a> {
    fn new(s: &'a str) -> Self {
        Self {
            raw: s,
            pos: 0,
            var_name: None,
            comment_tracker: CommentType::default(),
            comment_lines: Vec::new(),
            expr_lines: Vec::new(),
            expr_offset: 0,
            var_spans: Vec::new(),
        }
    }

    /// Parses `|[each] name|` from the current position, advances `pos` past the
    /// closing `|`, and returns `(CaptureType, var_name)`.
    fn parse_capture(&mut self) -> Option<eyre::Result<(CaptureType, String)>> {
        let tail = &self.raw[self.pos..];
        let s = tail.trim_start();
        let trim_len = tail.len() - s.len();
        let s = s.strip_prefix('|')?;
        let pipe_end = s.find('|')?;
        let capture_raw = s[..pipe_end].trim();
        let result = match capture_raw
            .strip_prefix("each")
            .filter(|r| r.is_empty() || r.starts_with(char::is_whitespace))
        {
            Some(rest) => {
                let var = rest.trim();
                if let Err(e) = validate_capture_name(var) {
                    return Some(Err(e));
                }
                self.var_name = Some(var);
                (CaptureType::Element, var.to_string())
            }
            None => {
                if let Err(e) = validate_capture_name(capture_raw) {
                    return Some(Err(e));
                }
                self.var_name = Some(capture_raw);
                (CaptureType::Field, capture_raw.to_string())
            }
        };
        self.pos += trim_len + 1 + pipe_end + 1; // trim + '|' + capture + '|'
        Some(Ok(result))
    }

    /// Returns the unprocessed tail of `raw` after the last advance.
    fn remaining(&self) -> &'a str {
        &self.raw[self.pos..]
    }

    /// Finds the `{ ... }` body from the current position, advances `pos` past the
    /// closing `}`, and returns the trimmed inner content.
    ///
    /// Returns an error if there is any non-whitespace text between the current
    /// position and the opening `{`, or if no `{` is found at all.
    fn extract_body(&mut self) -> eyre::Result<&'a str> {
        let tail = &self.raw[self.pos..];
        let s = tail.trim_start();
        let trim_len = tail.len() - s.len();
        if !s.starts_with('{') {
            eyre::bail!(
                "unexpected text before closure body `{{`; \
                 expected `|name| {{ expr }}`, found `{s}`"
            );
        }
        let brace_start = 1; // s starts with '{'
        let inner = &s[brace_start..];
        let mut depth = 0usize;
        let brace_end = inner
            .char_indices()
            .find_map(|(i, c)| match c {
                '{' => {
                    depth += 1;
                    None
                }
                '}' if depth == 0 => Some(i),
                '}' => {
                    depth -= 1;
                    None
                }
                _ => None,
            })
            .ok_or_else(|| eyre::eyre!("closure body is missing closing `}}`"))?;
        self.pos += trim_len + brace_start + brace_end + 1;
        Ok(inner[..brace_end].trim())
    }

    /// Strips a trailing `//`-style line comment, returning only the code that
    /// precedes it. `//` inside a Solidity string literal (`"..."` or `'...'`,
    /// with `\` escape handling) or inside a `/* ... */` block comment is not
    /// treated as a comment start.
    fn strip_line_comment(l: &'a str) -> &'a str {
        let mut quote: Option<char> = None;
        let mut escaped = false;
        let mut in_block = false;
        let mut skip_next = false;
        for (i, c) in l.char_indices() {
            if skip_next {
                skip_next = false;
                continue;
            }
            if escaped {
                escaped = false;
                continue;
            }
            if in_block {
                if c == '*' && l.as_bytes().get(i + 1) == Some(&b'/') {
                    in_block = false;
                    skip_next = true;
                }
                continue;
            }
            match quote {
                None => match c {
                    '"' | '\'' => quote = Some(c),
                    '/' if l.as_bytes().get(i + 1) == Some(&b'*') => {
                        in_block = true;
                        skip_next = true;
                    }
                    '/' if l.as_bytes().get(i + 1) == Some(&b'/') => {
                        return l[..i].trim_end();
                    }
                    _ => {}
                },
                Some(q) if c == q => quote = None,
                Some(_) if c == '\\' => escaped = true,
                _ => {}
            }
        }
        l
    }

    /// Handles one line while already inside a `/* ... */` block comment.
    /// Exits the block on `*/`, and captures any expression text that follows on the same line.
    fn mark_in_block_comment(&mut self, l: &'a str) {
        if let Some(close) = l.find("*/") {
            self.comment_lines.push(&l[..close + 2]);
            self.comment_tracker.exit_comment();
            let after = Self::strip_line_comment(l[close + 2..].trim());
            if !after.is_empty() {
                self.push_line(after);
            }
        } else {
            self.comment_lines.push(l);
        }
    }

    /// Classifies a single trimmed, non-empty line into `comment_lines` or `expr_lines`.
    /// Leading `//` and `/* */` lines before the first expression become `comment_lines`.
    /// Once expression lines have started, standalone `//` and `/* */` comment lines are
    /// silently dropped; inline `//` comments are stripped from expression lines.
    fn handle_line(&mut self, l: &'a str) {
        if self.comment_tracker.is_multiline() {
            self.mark_in_block_comment(l);
        } else if !self.expr_lines.is_empty() {
            if l.starts_with("//") {
                // trailing standalone line comment — drop it
            } else if l.starts_with("/*") {
                if let Some(close) = l.find("*/") {
                    // inline block comment on its own line; grab any code after `*/`
                    let after = Self::strip_line_comment(l[close + 2..].trim());
                    if !after.is_empty() {
                        self.push_line(after);
                    }
                } else {
                    self.comment_tracker.set_multiline();
                }
            } else {
                self.push_line(Self::strip_line_comment(l));
            }
        } else if l.starts_with("//") {
            self.comment_lines.push(l);
        } else if l.starts_with("/*") {
            if let Some(close) = l.find("*/") {
                self.comment_lines.push(&l[..close + 2]);
                let after = Self::strip_line_comment(l[close + 2..].trim());
                if !after.is_empty() {
                    self.push_line(after);
                }
            } else {
                self.comment_lines.push(l);
                self.comment_tracker.set_multiline();
            }
        } else {
            self.push_line(Self::strip_line_comment(l));
        }
    }

    /// Splits `body` into trimmed non-empty lines and classifies each into
    /// `comment_lines` or `expr_lines`. Leading `//` and `/* */`
    /// lines before the first expression are treated as doc comments; everything
    /// else is treated as expression content.
    fn classify_lines(&mut self, body: &'a str) {
        for line in body.lines() {
            let l = line.trim();
            if !l.is_empty() {
                self.handle_line(l);
            }
        }
    }

    /// Pushes `line` onto `expr_lines` and records byte ranges within the eventual
    /// `expr_lines.join(" ")` where `var_name` should be substituted.
    ///
    /// Occurrences inside Solidity string literals (`"..."` / `'...'`, with `\` escape
    /// handling) and non-word-boundary hits are skipped. Solidity strings cannot span
    /// lines, so string-literal state resets fresh for each call.
    fn push_line(&mut self, line: &'a str) {
        if let Some(var) = self.var_name {
            let line_start = self.expr_offset;
            let mut remaining = line;
            let mut inner_offset = 0usize;
            let mut quote: Option<char> = None;
            let mut escaped = false;
            let mut in_block = false;
            // Before the first expr line there is no leading separator; for subsequent
            // lines `join(" ")` inserts a space, which counts as a word boundary.
            let mut last_char: Option<char> = if self.expr_lines.is_empty() {
                None
            } else {
                Some(' ')
            };

            while let Some(pos) = remaining.find(var) {
                let before = &remaining[..pos];
                let after = &remaining[pos + var.len()..];

                // Advance string-literal and block-comment state over `before`.
                let in_non_code = {
                    let mut skip_next = false;
                    for (i, c) in before.char_indices() {
                        if skip_next {
                            skip_next = false;
                            continue;
                        }
                        if escaped {
                            escaped = false;
                            continue;
                        }
                        if in_block {
                            if c == '*' && before.as_bytes().get(i + 1) == Some(&b'/') {
                                in_block = false;
                                skip_next = true;
                            }
                            continue;
                        }
                        match quote {
                            None => {
                                if c == '"' || c == '\'' {
                                    quote = Some(c);
                                } else if c == '/' && before.as_bytes().get(i + 1) == Some(&b'*') {
                                    in_block = true;
                                    skip_next = true;
                                }
                            }
                            Some(q) if c == q => quote = None,
                            Some(_) if c == '\\' => escaped = true,
                            _ => {}
                        }
                    }
                    quote.is_some() || in_block
                };

                let left_char = if before.is_empty() {
                    last_char
                } else {
                    before.chars().last()
                };
                let is_ident = |c: char| c.is_alphanumeric() || c == '_';
                let left_ok = left_char.is_none_or(|c| !is_ident(c) && c != '.');
                let right_ok = after.chars().next().is_none_or(|c| !is_ident(c));

                if left_ok && right_ok && !in_non_code {
                    let abs_start = line_start + inner_offset + pos;
                    self.var_spans.push(abs_start..abs_start + var.len());
                }

                last_char = var.chars().last();
                inner_offset += pos + var.len();
                remaining = after;
            }
        }
        // +1 accounts for the space `join(" ")` inserts before the next line.
        self.expr_offset += line.len() + 1;
        self.expr_lines.push(line);
    }
}

/// Parses a closure of the form `|[each] capture| { body }` and returns a single
/// `AssertDef` for the body expression. Any leading `//` or `/* */` Solidity comment
/// lines are extracted into `AssertDef::comment`; everything else is the expression.
///
/// Each `assert = "..."` annotation key produces exactly one `AssertDef`. Use multiple
/// `assert = ...` attributes for multiple postconditions.
///
/// - Returns `None` if the string doesn't look like a closure (no leading `|` or no body).
/// - Returns `Some(Err(...))` if the capture name is invalid or the body is empty.
/// - Returns `Some(Ok(...))` with a single-element vec on success.
pub(crate) fn parse_closure(s: &str) -> Option<eyre::Result<Vec<AssertDef>>> {
    let mut visitor = ClosureVisitor::new(s.trim());
    let (captured, var) = match visitor.parse_capture() {
        Some(Ok(t)) => t,
        Some(Err(e)) => return Some(Err(e)),
        None => return None,
    };
    let body = match visitor.extract_body() {
        Ok(b) => b,
        Err(e) => return Some(Err(e)),
    };
    let tail = visitor.remaining().trim();
    if !tail.is_empty() {
        return Some(Err(eyre::eyre!(
            "unexpected text after closure body `}}`; \
             expected `|name| {{ expr }}`, found `{tail}`"
        )));
    }
    visitor.classify_lines(body);
    // Strip a trailing `;` so that `|r| { r.a > 0; }` does not emit `require(r.a > 0;)`.
    // var_spans are unaffected: they are byte ranges into the joined string that all precede
    // the semicolon.
    let expr = visitor
        .expr_lines
        .join(" ")
        .trim_end_matches(|c: char| c == ';' || c.is_whitespace())
        .to_string();
    if expr.is_empty() {
        return Some(Err(eyre::eyre!(
            "assert closure body for `{var}` contains no boolean expressions"
        )));
    }
    Some(Ok(vec![AssertDef {
        captured,
        comment: visitor.comment_lines.join("\n"),
        var_spans: visitor.var_spans,
        expr,
    }]))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_assert_capture_errors() {
        // empty capture
        let err = parse_closure(r#"|| { true }"#)
            .unwrap()
            .unwrap_err()
            .to_string();
        assert!(err.contains("empty capture name"), "wrong error: {err}");

        // non-identifier capture name
        let err = parse_closure(r#"|2bad| { true }"#)
            .unwrap()
            .unwrap_err()
            .to_string();
        assert!(err.contains("not a valid identifier"), "wrong error: {err}");

        // empty capture after `each`
        let err = parse_closure(r#"|each | { true }"#)
            .unwrap()
            .unwrap_err()
            .to_string();
        assert!(err.contains("empty capture name"), "wrong error: {err}");

        // missing braces
        let err = parse_closure(r#"|x| x > 0"#)
            .unwrap()
            .unwrap_err()
            .to_string();
        assert!(
            err.contains("unexpected text before closure body"),
            "wrong error: {err}"
        );

        // non-whitespace after closing `}`
        let err = parse_closure(r#"|r| { r.a > 0 } && r.b > 0"#)
            .unwrap()
            .unwrap_err()
            .to_string();
        assert!(
            err.contains("unexpected text after closure body"),
            "wrong error: {err}"
        );
    }

    #[test]
    fn test_assert_empty_body() {
        // An empty closure body must be an error, not a silent no-op.
        let err = parse_closure(r#"|r| { }"#)
            .unwrap()
            .unwrap_err()
            .to_string();
        assert!(err.contains("no boolean expressions"), "wrong error: {err}");

        // A body containing only a comment must also be an error.
        let err = parse_closure(r#"|r| { // just a comment }"#)
            .unwrap()
            .unwrap_err()
            .to_string();
        assert!(err.contains("no boolean expressions"), "wrong error: {err}");
    }

    #[test]
    fn test_assert_solidity_string_literals_via_closure() {
        // Collision: var name appears both as a real reference and inside a string
        // literal. Only the real reference should become a span.
        let defs = parse_closure(r#"|s| { keccak256(bytes(s.name)) != keccak256("s") }"#)
            .unwrap()
            .unwrap();
        let def = &defs[0];
        assert_eq!(def.expr, r#"keccak256(bytes(s.name)) != keccak256("s")"#);
        assert_eq!(
            def.var_spans.len(),
            1,
            "expected exactly one span, got {:?}",
            def.var_spans
        );
        assert_eq!(&def.expr[def.var_spans[0].clone()], "s");

        // Escaped quote: `"\""` must not close the string early.
        let defs = parse_closure(r#"|s| { s.ok && keccak256("\"s\"") == h }"#)
            .unwrap()
            .unwrap();
        let def = &defs[0];
        assert_eq!(
            def.var_spans.len(),
            1,
            "expected exactly one span, got {:?}",
            def.var_spans
        );
        assert_eq!(&def.expr[def.var_spans[0].clone()], "s");

        // `'` inside a `/* ... */` block comment must not open a string literal:
        // capture names after the comment must still be detected.
        let defs = parse_closure("|r| { r.ok && /* r's note */ r.value > 0 }")
            .unwrap()
            .unwrap();
        let def = &defs[0];
        assert_eq!(def.expr, "r.ok && /* r's note */ r.value > 0");
        assert_eq!(
            def.var_spans.len(),
            2,
            "expected two spans, got {:?}",
            def.var_spans
        );
        assert_eq!(&def.expr[def.var_spans[0].clone()], "r");
        assert_eq!(&def.expr[def.var_spans[1].clone()], "r");
    }

    #[test]
    fn test_assert_trailing_semicolon() {
        // A trailing `;` on the expression must be stripped so that the generated
        // `require(expr)` is valid Solidity (not `require(expr;)`).
        let defs = parse_closure("|r| { r.a > 0; }").unwrap().unwrap();
        assert_eq!(defs[0].expr, "r.a > 0");

        // Semicolons in the middle of an expression are left alone.
        let defs = parse_closure("|r| { r.a > 0 }").unwrap().unwrap();
        assert_eq!(defs[0].expr, "r.a > 0");
    }

    #[test]
    fn test_assert_trailing_line_comments() {
        // Inline `//` comment at the end of the expression line must be stripped so
        // that the closing `);` of the generated `require()` is not swallowed.
        let defs = parse_closure("|b| { b.length > 0 // non-empty }")
            .unwrap()
            .unwrap();
        assert_eq!(defs[0].expr, "b.length > 0");

        // Standalone `//` comment line after the expression must be dropped.
        let defs = parse_closure("|b| {\n    b.length > 0\n    // trailing comment\n}")
            .unwrap()
            .unwrap();
        assert_eq!(defs[0].expr, "b.length > 0");

        // Continuation lines after a trailing `//` are still captured.
        let defs =
            parse_closure("|b| {\n    b.length > 0\n    // mid comment\n    && b.length < 100\n}")
                .unwrap()
                .unwrap();
        assert_eq!(defs[0].expr, "b.length > 0 && b.length < 100");

        // `//` inside a string literal must not be treated as a comment start.
        let defs = parse_closure(r#"|b| { b == "http://x" // trailing }"#)
            .unwrap()
            .unwrap();
        assert_eq!(defs[0].expr, r#"b == "http://x""#);

        // `//` inside a `/* ... */` inline block comment must not cut the expression:
        // `/* see https://x */` should be preserved in the expr, not truncated at `//`.
        let defs = parse_closure("|r| { r.value > 0 /* see https://x.com/path */ }")
            .unwrap()
            .unwrap();
        assert_eq!(defs[0].expr, "r.value > 0 /* see https://x.com/path */");
    }
}
