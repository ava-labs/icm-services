//! Parsing of the comment text that annotations live in: finding an annotation, splitting its
//! arguments, and stripping the comment prefixes from multi-line values.

/// Splits the argument list of the `{open}...)` annotation in `comment` (`open` being e.g.
/// `#[pack(`) on top-level commas, returning each argument trimmed. Parentheses are balanced and
/// quoted strings are skipped, so constant expressions such as `type(uint16).max` or
/// `Lib.f(a, b)` survive intact. Returns `Ok(None)` if the annotation is absent, and an error if
/// it is present but a quoted string or its parentheses never close: a mistyped annotation must
/// not be silently treated as a missing one.
pub fn annotation_args<'a>(comment: &'a str, open: &str) -> eyre::Result<Option<Vec<&'a str>>> {
    let Some(annotation_start) = comment.find(open) else {
        return Ok(None);
    };
    let start = annotation_start + open.len();
    let mut depth = 0usize;
    let mut quoted = false;
    // Tracks `{...}` depth inside a quoted value. While a closure body like `"|b| { expr }"`
    // is inside its outer quotes, inner `"..."` Solidity string literals must not toggle
    // `quoted`. The rule mirrors `split_args` and `find_closing_paren`: quote-toggling is
    // suppressed while `brace_depth > 0`, and braces only count while already quoted.
    let mut brace_depth = 0usize;
    let mut args = Vec::new();
    let mut arg_start = start;
    for (i, byte) in comment.bytes().enumerate().skip(start) {
        match byte {
            b'"' if brace_depth == 0 => quoted = !quoted,
            b'{' if quoted => brace_depth += 1,
            b'}' if quoted && brace_depth > 0 => brace_depth -= 1,
            _ if quoted => {}
            b'(' => depth += 1,
            b')' if depth > 0 => depth -= 1,
            b')' => {
                args.push(comment[arg_start..i].trim());
                return Ok(Some(args));
            }
            b',' if depth == 0 => {
                args.push(comment[arg_start..i].trim());
                arg_start = i + 1;
            }
            _ => {}
        }
    }
    // Quote the offending line rather than the whole comment block.
    let annotation = comment[annotation_start..]
        .lines()
        .next()
        .unwrap_or("")
        .trim_end();
    let problem = if quoted || brace_depth > 0 {
        "unterminated string"
    } else {
        "unbalanced parentheses"
    };
    eyre::bail!("{problem} in annotation `{annotation}`")
}

/// The text between the parentheses of the `{open}...)` annotation in `comment`, with the comment
/// prefixes of a multi-line annotation stripped, ready for [`split_args`]. Returns `Ok(None)` if
/// the annotation is absent, and an error if it is malformed. `location` names where the
/// annotation sits, for the error message.
pub(crate) fn annotation_text(
    comment: &str,
    open: &str,
    location: &str,
) -> eyre::Result<Option<String>> {
    // annotation_args detects malformed annotations and tells us whether this one is present.
    // CommentVisitor does the extraction, since annotation_args does not strip the `//` / `* `
    // prefixes of a multi-line annotation.
    let Some(_) = annotation_args(comment, open)? else {
        return Ok(None);
    };
    let args_start = comment.find(open).unwrap() + open.len(); // safe: annotation_args found it
    let Some(closing) = find_closing_paren(&comment[args_start..]) else {
        eyre::bail!("`{open}...)` annotation on {location} has an unclosed `(`");
    };
    let segments = CommentVisitor::new(comment, args_start, args_start + closing).parse();
    Ok(Some(join_segments(&segments)))
}

/// Tracks whether the visitor is currently inside a Solidity comment inside a
/// closure body. Used by both `CommentVisitor` (to avoid mis-stripping `//`
/// that is content inside a string literal) and `ClosureVisitor` (to classify
/// lines as comment vs expression).
#[derive(Default)]
pub(crate) enum CommentType {
    /// Inside a `//` line comment.
    Comment,
    /// Inside a `/* ... */` block comment.
    Multiline,
    /// Not inside any comment.
    #[default]
    None,
}

impl CommentType {
    pub(crate) fn in_comment(&self) -> bool {
        !matches!(self, CommentType::None)
    }

    pub(crate) fn is_multiline(&self) -> bool {
        matches!(self, CommentType::Multiline)
    }

    pub(crate) fn set_comment(&mut self) {
        *self = CommentType::Comment;
    }

    pub(crate) fn set_multiline(&mut self) {
        *self = CommentType::Multiline;
    }

    pub(crate) fn exit_comment(&mut self) {
        *self = CommentType::None;
    }
}

/// Whether the annotation lives inside a `//`-style or `/* */`-style comment.
/// Used by [`CommentVisitor`] to decide which line-start prefix to strip inside
/// a quoted closure body.
pub(crate) enum AnnotationStyle {
    /// Annotation is in a `//`-style comment, or inside a single-line `/* ... */`
    /// block that closes before the first `\n`. In either case, `//` at line-start
    /// inside a quoted closure body is an annotation-continuation prefix and should
    /// be stripped.
    LineComment,
    /// Annotation is in a multi-line `/* */`-style comment; `//` at line-start
    /// inside a quoted closure body is a Solidity comment, not a prefix.
    BlockComment,
}

impl AnnotationStyle {
    /// Detects the style from the full comment string. Returns
    /// [`AnnotationStyle::BlockComment`] when `comment` starts with `/*` and
    /// the closing `*/` does not appear before the first `\n` (i.e. the block
    /// spans multiple lines). Everything else — `//` comments, single-line
    /// `/* */`, or bare annotations — is [`AnnotationStyle::LineComment`].
    fn new(comment: &str) -> Self {
        let trimmed = comment.trim_start();
        if trimmed.starts_with("/*") {
            let first_newline = trimmed.find('\n').unwrap_or(trimmed.len());
            if !trimmed[..first_newline].contains("*/") {
                return AnnotationStyle::BlockComment;
            }
        }
        AnnotationStyle::LineComment
    }

    fn is_line(&self) -> bool {
        matches!(self, AnnotationStyle::LineComment)
    }

    fn is_block(&self) -> bool {
        matches!(self, AnnotationStyle::BlockComment)
    }
}

/// How two adjacent segments should be joined when reconstructing the args string.
#[derive(Clone, Copy)]
pub(crate) enum SegSep {
    /// Outside a quoted value — a newline is just a line-continuation marker.
    Space,
    /// Inside a quoted value — the newline is content-significant and must be
    /// preserved so that multi-line assert bodies keep their line structure.
    Newline,
}

impl SegSep {
    fn as_str(self) -> &'static str {
        match self {
            SegSep::Space => " ",
            SegSep::Newline => "\n",
        }
    }
}

/// One piece of the args string after comment prefixes have been stripped, together
/// with the separator that should precede it when the segments are joined.
pub(crate) struct Segment<'a> {
    /// Separator to insert before this segment when joining (ignored for the
    /// first non-empty segment).
    pub(crate) sep: SegSep,
    /// The text of this segment (annotation comment prefixes already excluded).
    pub(crate) statement: &'a str,
}

/// Strips annotation comment prefixes (`//`, `///`, `* `) from a raw multi-line annotation
/// argument string, producing a flat list of [`Segment`]s ready to be joined into a single
/// expression string.
///
/// Lines inside a double-quoted value (e.g. a closure body) are treated as content rather
/// than comment syntax, so Solidity `//` and `/* */` inside those values are left intact.
pub(crate) struct CommentVisitor<'a> {
    raw: &'a str,
    pos: usize,
    segments: Vec<Segment<'a>>,
    seg_start: usize,
    /// Separator to use for the *next* segment: `Space` outside a quoted value,
    /// `Newline` inside (preserves closure body line structure).
    seg_sep: SegSep,
    /// True at the logical start of a line (after `\n` or at position 0, possibly
    /// after whitespace). Used to distinguish a `//` annotation prefix from
    /// mid-line content such as `http://`.
    newline: bool,
    in_quotes: bool,
    brace_depth: usize,
    comment_tracker: CommentType,
    annotation_style: AnnotationStyle,
}

impl<'a> CommentVisitor<'a> {
    pub(crate) fn new(full_comment: &'a str, start: usize, end: usize) -> Self {
        Self {
            raw: &full_comment[start..end],
            pos: 0,
            segments: Vec::new(),
            seg_start: 0,
            seg_sep: SegSep::Space,
            in_quotes: false,
            newline: true,
            brace_depth: 0,
            comment_tracker: CommentType::default(),
            annotation_style: AnnotationStyle::new(full_comment),
        }
    }

    /// Runs the visitor to completion and returns the collected segments.
    pub(crate) fn parse(mut self) -> Vec<Segment<'a>> {
        while self.pos < self.raw.len() {
            self.handle_byte();
        }
        let end = self.raw.len();
        self.push_segment(end, 0);
        self.segments
    }

    /// Processes one logical unit starting at `self.pos`. Calls each `mark_*` helper in
    /// order, then advances `pos` by the number of bytes consumed (1–3 depending on the
    /// token at the current position).
    fn handle_byte(&mut self) {
        let pos = self.pos;
        let advance_by = self.advance_by(pos);
        let byte = self.raw.as_bytes()[pos];

        self.mark_in_quotes(byte);
        self.mark_brace_depth(byte);
        self.mark_segment(pos, advance_by);
        self.mark_comments(pos);
        // this should be done last so that it doesn't interfere with previous checks
        self.mark_newline(byte);

        self.pos += advance_by;
    }

    /// Returns how many bytes `handle_byte` should consume at `pos`. Multi-byte tokens
    /// (`*/`, `//`, `///`, `* `) are consumed in one step so that their constituent bytes
    /// are never individually re-examined as potential comment or segment boundaries.
    fn advance_by(&self, pos: usize) -> usize {
        let b = self.raw.as_bytes()[pos];
        match b {
            b'*' if self.comment_tracker.is_multiline() => match self.raw.as_bytes().get(pos + 1) {
                Some(b'/') => 2,
                _ => 1,
            },
            // Annotation block-comment continuation prefix `* ` or bare `*` at line start.
            // Inside a quoted value, only consume as a prefix unit when the annotation uses
            // block-comment style; in a line-comment annotation a `*` here is Solidity content.
            b'*' if self.newline
                && !self.comment_tracker.is_multiline()
                && (!self.in_quotes || self.annotation_style.is_block()) =>
            {
                match self.raw.as_bytes().get(pos + 1) {
                    Some(&b' ') => 2,
                    _ => 1,
                }
            }
            // Annotation line-comment prefix `//` / `///` at line-start, or outside quotes.
            // Inside a quoted value, only consume as a prefix unit when the annotation uses
            // line-comment style; in a block-comment annotation a `//` here is a Solidity comment.
            b'/' if (!self.in_quotes || (self.newline && self.annotation_style.is_line()))
                && self.raw.as_bytes().get(pos + 1) == Some(&b'/') =>
            {
                if self.raw.as_bytes().get(pos + 2) == Some(&b'/') {
                    3
                } else {
                    2
                }
            }
            b'/' if !self.comment_tracker.in_comment() => match self.raw.as_bytes().get(pos + 1) {
                Some(&b'/') | Some(&b'*') => 2,
                _ => 1,
            },
            _ => 1,
        }
    }

    /// Toggles `in_quotes` on each `"` that appears outside a brace block. Braces inside
    /// a quoted value are not Rust string delimiters, so the toggle is suppressed while
    /// `brace_depth > 0`.
    fn mark_in_quotes(&mut self, byte: u8) {
        if byte == b'"' && self.brace_depth == 0 {
            self.in_quotes = !self.in_quotes;
        }
    }

    /// Tracks the nesting depth of `{ }` pairs inside a quoted value. This depth is used
    /// by `mark_in_quotes` to suppress quote-toggle on a `"` that opens a Solidity string
    /// literal inside a closure body, and by `mark_comments` to gate Solidity comment
    /// tracking to lines that are actually inside a closure body.
    fn mark_brace_depth(&mut self, b: u8) {
        if b == b'{' && self.in_quotes {
            self.brace_depth += 1;
        } else if b == b'}' && self.in_quotes && self.brace_depth > 0 {
            self.brace_depth -= 1;
        }
    }

    /// Updates `comment_tracker` as the visitor crosses comment boundaries. Outside a
    /// quoted closure value this is a no-op — annotation `//` prefixes are handled by
    /// `mark_segment`, not here. Inside a quoted closure value (`in_quotes &&
    /// brace_depth > 0`) it detects `//` and `/* */` so that `mark_segment` does not
    /// misidentify Solidity comment syntax as an annotation prefix.
    fn mark_comments(&mut self, pos: usize) {
        match self.raw.as_bytes()[pos] {
            b'*' if self.comment_tracker.is_multiline() => {
                if let Some(b'/') = self.raw.as_bytes().get(pos + 1) {
                    self.push_comment();
                }
            }
            // `\n` ends a line comment (`//`) but NOT a block comment (`/* */`).
            b'\n' if !self.comment_tracker.is_multiline() => {
                self.push_comment();
            }
            // Track Solidity `//` and `/* */` inside a closure body (in_quotes && brace_depth > 0).
            // `!newline` ensures annotation `//` line-start prefixes are not mis-tracked —
            // they are stripped by mark_segment; a Solidity `//` only appears mid-line
            // (newline = false) after the annotation prefix has been consumed.
            b'/' if self.in_quotes
                && self.brace_depth > 0
                && !self.newline
                && !self.comment_tracker.in_comment() =>
            {
                match self.raw.as_bytes().get(pos + 1) {
                    Some(&b'/') => self.comment_tracker.set_comment(),
                    Some(&b'*') => self.comment_tracker.set_multiline(),
                    _ => {}
                }
            }
            _ => {}
        }
    }

    /// Clears the active Solidity comment state. Called when a comment terminator is
    /// reached (`\n` for `//`, `*/` for `/* */`).
    fn push_comment(&mut self) {
        self.comment_tracker.exit_comment();
    }

    /// Decides whether the byte at `pos` starts a segment boundary and, if so, closes
    /// the current segment and begins a new one. Boundaries are:
    /// - `* ` / `*` at line-start — block-comment continuation prefix, stripped entirely.
    /// - `\n` — ends the current line; the newline itself is excluded from both segments.
    ///   Sets `seg_sep` to `Newline` inside a quoted value and `Space` outside.
    /// - `//` / `///` at line-start (or inside quotes where `newline` is true) — annotation
    ///   comment prefix, stripped by advancing past the slashes.
    fn mark_segment(&mut self, pos: usize, advance_by: usize) {
        match self.raw.as_bytes()[pos] {
            // `* ` or `*` block-comment continuation prefix at start of line.
            // Inside a quoted value, only strip when the annotation uses block-comment style;
            // in a line-comment annotation a `*` at line-start is Solidity content.
            b'*' if self.newline && (!self.in_quotes || self.annotation_style.is_block()) => {
                self.push_segment(pos, advance_by)
            }
            b'\n' => {
                // Skip the newline itself so it doesn't appear at the head of the next segment.
                self.push_segment(pos, 1);
                // Inside a quoted value the newline is content-significant:
                // subsequent segments on new lines should be joined with `\n`
                // so the multi-line structure survives into the expression.
                self.seg_sep = if self.in_quotes {
                    SegSep::Newline
                } else {
                    SegSep::Space
                };
            }
            // `//` or `///` annotation comment prefix: strip the leading slashes.
            // Inside a quoted value, only strip when the annotation uses line-comment style;
            // in a block-comment annotation a `//` at line-start is a Solidity comment.
            b'/' if (!self.in_quotes || (self.newline && self.annotation_style.is_line()))
                && self.raw.as_bytes().get(pos + 1) == Some(&b'/') =>
            {
                self.push_segment(pos, advance_by);
            }
            _ => {}
        }
    }

    /// Closes the segment `[seg_start, pos)` and sets `seg_start` to `pos + skip`,
    /// effectively consuming `skip` bytes of delimiter that should not appear in either
    /// the current or the next segment.
    fn push_segment(&mut self, pos: usize, skip: usize) {
        self.segments.push(Segment {
            sep: self.seg_sep,
            statement: &self.raw[self.seg_start..pos],
        });
        self.seg_start = pos + skip;
    }

    /// Maintains the `newline` flag: set to `true` after `\n` and kept `true` through
    /// subsequent whitespace, cleared to `false` on the first non-whitespace byte. This
    /// distinguishes a `//` annotation prefix at the logical line-start from mid-line `//`
    /// such as in `http://`.
    fn mark_newline(&mut self, b: u8) {
        if b == b'\n' {
            self.newline = true;
        } else if !matches!(b, b' ' | b'\t') {
            self.newline = false;
        }
    }
}

/// Assembles a flat string from visitor segments, joining with the per-segment separator
/// and skipping empty statements.
pub(crate) fn join_segments(segments: &[Segment<'_>]) -> String {
    let mut result = String::new();
    for seg in segments {
        let s = seg.statement;
        if s.is_empty() {
            continue;
        }
        if !result.is_empty() {
            result.push_str(seg.sep.as_str());
        }
        result.push_str(s);
    }
    result
}

/// Finds the index of the `)` that closes the current paren level, skipping
/// over any nested `(...)` pairs and `"..."` quoted strings.
/// Returns `None` if no such `)` exists.
pub(crate) fn find_closing_paren(s: &str) -> Option<usize> {
    let mut depth = 0usize;
    let mut in_quotes = false;
    let mut brace_depth = 0usize;
    for (i, c) in s.char_indices() {
        match c {
            '"' if brace_depth == 0 => in_quotes = !in_quotes,
            '{' if in_quotes => brace_depth += 1,
            '}' if in_quotes && brace_depth > 0 => brace_depth -= 1,
            '(' if !in_quotes => depth += 1,
            ')' if !in_quotes => {
                if depth == 0 {
                    return Some(i);
                }
                depth -= 1;
            }
            _ => {}
        }
    }
    None
}

/// Splits `s` on commas that are outside of `"..."` quoted strings and outside
/// unquoted parentheses (so `Lib.f(a, b)` is not split on the inner comma).
pub(crate) fn split_args(s: &str) -> Vec<&str> {
    let mut result = Vec::new();
    let mut start = 0;
    let mut in_quotes = false;
    let mut brace_depth = 0usize;
    let mut paren_depth = 0usize;
    for (i, c) in s.char_indices() {
        match c {
            '"' if brace_depth == 0 => in_quotes = !in_quotes,
            '{' if in_quotes => brace_depth += 1,
            '}' if in_quotes && brace_depth > 0 => brace_depth -= 1,
            '(' if !in_quotes => paren_depth += 1,
            ')' if !in_quotes && paren_depth > 0 => paren_depth -= 1,
            ',' if !in_quotes && paren_depth == 0 => {
                result.push(&s[start..i]);
                start = i + 1;
            }
            _ => {}
        }
    }
    result.push(&s[start..]);
    result
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_annotation_args() {
        let args = |comment: &'static str, open: &str| annotation_args(comment, open).unwrap();
        assert_eq!(args("#[pack()]", "#[pack("), Some(vec![""]));
        assert_eq!(args("#[pack(ignore)]", "#[pack("), Some(vec!["ignore"]));
        assert_eq!(
            args("/// #[unpack(contract = \"Foo\", calldata)]", "#[unpack("),
            Some(vec!["contract = \"Foo\"", "calldata"])
        );
        // parentheses in a constant expression do not end the argument list
        assert_eq!(
            args(
                "#[unpack(length = type(uint16).max, method = \"Lib.f\")]",
                "#[unpack("
            ),
            Some(vec!["length = type(uint16).max", "method = \"Lib.f\""])
        );
        // nor do commas nested inside them
        assert_eq!(
            args("#[pack(length = Lib.f(a, b) * (1 + 2))]", "#[pack("),
            Some(vec!["length = Lib.f(a, b) * (1 + 2)"])
        );
        // delimiters inside a quoted value are literal
        assert_eq!(
            args("#[pack(method = \"f(a,b)\", ignore)]", "#[pack("),
            Some(vec!["method = \"f(a,b)\"", "ignore"])
        );
        // a Solidity string literal inside a closure value must not desync the scanner:
        // the `"` that opens/closes the inner literal must not be treated as the end of
        // the outer quoted annotation value, so a `,` inside the literal must not split.
        assert_eq!(
            args(
                r#"#[pack(assert = "|b| { b == "foo, bar" }", name = "X")]"#,
                "#[pack("
            ),
            Some(vec![
                r#"assert = "|b| { b == "foo, bar" }""#,
                r#"name = "X""#
            ])
        );
        // `{` and `}` in an unquoted expression do not confuse the scanner
        assert_eq!(
            args("#[pack(length = foo({bar}))]", "#[pack("),
            Some(vec!["length = foo({bar})"])
        );
        // an absent annotation is not an error
        assert_eq!(args("#[pack]", "#[pack("), None);
        assert_eq!(args("#[unpack()]", "#[pack("), None);
    }

    #[test]
    fn test_annotation_args_malformed() {
        // a present but malformed annotation is an error rather than an absent annotation, and
        // the message quotes only the offending line of the comment
        let err = annotation_args("/// #[pack(length = (1 + 2]\n/// more docs", "#[pack(")
            .unwrap_err()
            .to_string();
        assert_eq!(
            err,
            "unbalanced parentheses in annotation `#[pack(length = (1 + 2]`"
        );
        let err = annotation_args("#[unpack(method = \"Foo.bar)]", "#[unpack(")
            .unwrap_err()
            .to_string();
        assert_eq!(
            err,
            "unterminated string in annotation `#[unpack(method = \"Foo.bar)]`"
        );
    }
}
