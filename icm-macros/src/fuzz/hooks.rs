//! This module contains the tools the fuzz rule uses to read `#[fuzz(...)]` annotations.
//! Unlike `#[pack]` and `#[unpack]`, the annotation carries only what a generated factory cannot
//! infer. On a field, `method` says how to build a value of a type the rule has no way to build
//! itself. On a struct, `ignore` opts it out of having a factory at all.

use reforge::PreprocessingData;
use solar::sema::Gcx;
use solar::sema::hir::Struct;

use crate::common::{annotation_text, split_args};

/// Per-field fuzz annotations.
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub struct FieldArgs {
    /// The name of a hand-written factory that builds the field's value, in place of the code the
    /// rule would generate. It is called as `method(next)`, with the stream already stepped, and
    /// returns the value and the advanced stream, like a generated factory.
    pub method: Option<String>,
}

/// Fetches the comment preceding `struct_def` and returns whether its `#[fuzz(...)]` annotation
/// opts it out of having a factory, or an error if the annotation is malformed.
pub fn parse_ignore(
    ctx: &Gcx,
    struct_def: &Struct<'_>,
    data: &mut PreprocessingData<'_>,
) -> eyre::Result<bool> {
    let comment = reforge::get_comment(ctx, struct_def.source, struct_def.span, data);
    parse_ignore_comment(comment.as_deref(), struct_def.name.as_str())
}

/// Pure string-parsing layer: whether the pre-fetched comment of a struct says `ignore`.
pub(crate) fn parse_ignore_comment(comment: Option<&str>, struct_name: &str) -> eyre::Result<bool> {
    let location = format!("`{struct_name}`");
    let Some(args) = comment
        .map(|c| annotation_text(c, "#[fuzz(", &location))
        .transpose()?
        .flatten()
    else {
        return Ok(false);
    };

    let mut ignore = false;
    for arg in split_args(&args) {
        match arg.trim() {
            "" => {}
            "ignore" => ignore = true,
            arg => match arg.split_once('=') {
                Some((key, _)) => {
                    eyre::bail!("unknown key `{}` in #[fuzz(...)] on {location}", key.trim())
                }
                None => eyre::bail!("unknown flag `{arg}` in #[fuzz(...)] on {location}"),
            },
        }
    }
    Ok(ignore)
}

/// Fetches the comment preceding each field of `struct_def` and parses its `#[fuzz(...)]`
/// annotation. Returns one entry per field in declaration order, defaulted where a field has no
/// annotation, or an error if an annotation is malformed.
pub fn parse_fields(
    ctx: &Gcx,
    struct_def: &Struct<'_>,
    data: &mut PreprocessingData<'_>,
) -> eyre::Result<Vec<FieldArgs>> {
    let comments: Vec<Option<String>> = struct_def
        .fields
        .iter()
        .map(|&field_id| {
            reforge::get_comment(
                ctx,
                struct_def.source,
                ctx.hir.variable(field_id).span,
                data,
            )
        })
        .collect();
    parse_comments(&comments, struct_def.name.as_str())
}

/// Pure string-parsing layer: parses the pre-fetched comment of each field, in order.
pub(crate) fn parse_comments(
    field_comments: &[Option<String>],
    struct_name: &str,
) -> eyre::Result<Vec<FieldArgs>> {
    field_comments
        .iter()
        .map(|comment| parse_field_args(comment.as_deref(), struct_name))
        .collect()
}

fn parse_field_args(comment: Option<&str>, struct_name: &str) -> eyre::Result<FieldArgs> {
    let location = format!("a field of `{struct_name}`");
    let Some(args) = comment
        .map(|c| annotation_text(c, "#[fuzz(", &location))
        .transpose()?
        .flatten()
    else {
        return Ok(FieldArgs::default());
    };

    let mut method = None;
    for arg in split_args(&args) {
        let arg = arg.trim();
        if arg.is_empty() {
            continue;
        }
        let Some((key, val)) = arg.split_once('=') else {
            eyre::bail!("unknown flag `{arg}` in #[fuzz(...)] on {location}");
        };
        match key.trim() {
            "method" => {
                let val = val.trim().trim_matches('"');
                if val.is_empty() {
                    eyre::bail!("empty `method` in #[fuzz(...)] on {location}");
                }
                method = Some(val.to_string());
            }
            key => eyre::bail!("unknown key `{key}` in #[fuzz(...)] on {location}"),
        }
    }
    Ok(FieldArgs { method })
}

#[cfg(test)]
mod tests {
    use super::*;

    fn parse(comments: &[Option<&str>]) -> eyre::Result<Vec<FieldArgs>> {
        let comments: Vec<_> = comments.iter().map(|c| c.map(str::to_string)).collect();
        parse_comments(&comments, "Foo")
    }

    #[test]
    fn test_no_annotation() {
        let fields = parse(&[None, Some("/// just docs"), Some("#[pack(ignore)]")]).unwrap();
        assert_eq!(fields, vec![FieldArgs::default(); 3]);
    }

    #[test]
    fn test_method() {
        let fields = parse(&[
            Some("#[fuzz(method=\"fuzzReceipts\")]"),
            None,
            Some("// #[fuzz(method = \"Lib.fuzzTag\")]"),
        ])
        .unwrap();
        assert_eq!(fields[0].method.as_deref(), Some("fuzzReceipts"));
        assert_eq!(fields[1], FieldArgs::default());
        assert_eq!(fields[2].method.as_deref(), Some("Lib.fuzzTag"));
    }

    #[test]
    fn test_alongside_other_annotations() {
        let fields = parse(&[Some("// #[pack(method=\"p\")]\n// #[fuzz(method=\"f\")]")]).unwrap();
        assert_eq!(fields[0].method.as_deref(), Some("f"));
    }

    #[test]
    fn test_multiline_annotation() {
        let fields = parse(&[Some("// #[fuzz(\n//     method=\"fuzzReceipts\"\n// )]")]).unwrap();
        assert_eq!(fields[0].method.as_deref(), Some("fuzzReceipts"));
    }

    #[test]
    fn test_empty_annotation_is_allowed() {
        let fields = parse(&[Some("#[fuzz()]")]).unwrap();
        assert_eq!(fields[0], FieldArgs::default());
    }

    #[test]
    fn test_ignore() {
        let ignore = |comment: Option<&str>| parse_ignore_comment(comment, "Foo").unwrap();
        assert!(!ignore(None));
        assert!(!ignore(Some("// #[pack()]\n// #[unpack()]")));
        assert!(!ignore(Some("// #[fuzz()]")));
        assert!(ignore(Some("// #[fuzz(ignore)]")));
        assert!(ignore(Some(
            "// #[pack()]\n// #[unpack()]\n// #[fuzz( ignore )]"
        )));
    }

    #[test]
    fn test_ignore_errors() {
        let err = |comment: &str| {
            parse_ignore_comment(Some(comment), "Foo")
                .unwrap_err()
                .to_string()
        };
        assert_eq!(
            err("#[fuzz(skip)]"),
            "unknown flag `skip` in #[fuzz(...)] on `Foo`"
        );
        assert_eq!(
            err("#[fuzz(method=\"x\")]"),
            "unknown key `method` in #[fuzz(...)] on `Foo`"
        );
    }

    #[test]
    fn test_errors() {
        let err = |comment: &str| parse(&[Some(comment)]).unwrap_err().to_string();

        assert_eq!(
            err("#[fuzz(skip)]"),
            "unknown flag `skip` in #[fuzz(...)] on a field of `Foo`"
        );
        assert_eq!(
            err("#[fuzz(length=3)]"),
            "unknown key `length` in #[fuzz(...)] on a field of `Foo`"
        );
        assert_eq!(
            err("#[fuzz(method=\"\")]"),
            "empty `method` in #[fuzz(...)] on a field of `Foo`"
        );
        assert!(
            err("#[fuzz(method=\"x\"").contains("unbalanced parentheses"),
            "an unclosed annotation must not be taken for an absent one"
        );
    }
}
