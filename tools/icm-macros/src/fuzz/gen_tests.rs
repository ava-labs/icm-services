//! Generates the fuzz test files: one round trip test for every struct that got a factory.
//!
//! The tests are real `.t.sol` files, kept under repo control next to the profile's other tests,
//! in `<profile>/tests/generated/<Source>.fuzz.t.sol`. `<Source>` is the file the struct is declared
//! in, and `<profile>` is the profile's source directory.
//!
//! The rule keeps them current. It renders each file and compares it with the one on disk: when
//! they match nothing happens, and when they differ it swaps the new text into the compile set,
//! so the run being compiled tests what the macros generate now, and rewrites the file on disk so
//! that the committed copy follows. A file that is not in the compile set yet is added to it.
//!
//! `setUp` tries a fixed number of seeds for each struct and keeps the ones whose value `pack` and
//! `unpack` accept. A generated `assert` that rejects a value reverts with no data, and `setUp`
//! skips such a seed. Any other revert is passed on, so a panic still fails.
//!
//! Each test then takes one of the kept seeds, builds the value with the struct's factory, packs
//! it, unpacks the result and checks that unpacking read every byte and that packing the unpacked
//! value gives the same bytes. When no field is skipped by either direction, the unpacked value
//! must also equal the built one. Nothing is ever discarded, so every run is a complete round trip,
//! and the value is rebuilt with gas metering paused, so that a test's gas is that of `pack`,
//! `unpack` and the checks.
//!
//! `pack` and `unpack` are called through a small harness contract, so that an `unpack` that takes
//! `calldata` can be called, and so that the buffer it is handed is a copy, which the memory form
//! overwrites as it reads. The harness also checks each seed in a call of its own, since memory is
//! only freed when a call returns, and many seeds in one frame run out of it.

use std::collections::{BTreeMap, BTreeSet};
use std::fmt::Write;
use std::path::{Component, Path, PathBuf};

use forge_fmt::FormatterConfig;
use foundry_compilers::artifacts::Source;
use reforge::PreprocessingData;
use reforge::span_utils::OriginalOffset;
use solar::ast::ContractKind;
use solar::sema::Gcx;
use solar::sema::hir::{ContractId, SourceId, StructId};

use super::builder::fuzz_fn_name;
use crate::common::qualified_type_name_at;
use crate::orchestrator::{FieldMode, ItemRecord, MacroKey, PackState};

/// What a generated file imports: a symbol, and the file it is declared in.
#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord)]
struct Import {
    source: PathBuf,
    symbol: String,
}

/// A function the generated file calls.
#[derive(Debug, Clone)]
struct Callable {
    /// The library it is declared in, or `None` at file level.
    library: Option<String>,
    name: String,
    import: Import,
}

impl Callable {
    /// How the generated file refers to the function.
    fn path(&self) -> String {
        match &self.library {
            Some(library) => format!("{library}.{}", self.name),
            None => self.name.clone(),
        }
    }
}

/// One round trip test.
#[derive(Debug, Clone)]
struct TestCase {
    /// Tells the test cases of a file apart: the struct's pack function, without its `pack`, and the
    /// library it is declared in.
    ident: String,
    /// The struct, as the generated file names it.
    type_name: String,
    type_import: Import,
    factory: Callable,
    pack: Callable,
    unpack: Callable,
    /// Whether the unpacked value has to equal the built one. A field that a direction skips is
    /// not carried by the bytes, so it does not.
    exact: bool,
}

/// A generated file: where it goes and what it holds.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct GeneratedFile {
    pub path: PathBuf,
    pub text: String,
}

/// Generates the test file of every source that declares a struct in `emitted`, and brings the
/// files up to date.
///
/// `emitted` is the structs that got a factory. A file that differs from the one on disk is
/// rewritten there too.
pub fn derive_fuzz_tests_with(
    ctx: &Gcx,
    data: &mut PreprocessingData<'_>,
    state: &PackState,
    emitted: &[StructId],
) -> foundry_compilers::error::Result<()> {
    let files = generated_files(ctx, data, state, emitted)
        .map_err(foundry_compilers::error::SolcError::msg)?;
    for file in files {
        sync(data, &file).map_err(foundry_compilers::error::SolcError::msg)?;
    }
    Ok(())
}

/// The files that hold the tests of `emitted`, in path order.
fn generated_files(
    ctx: &Gcx,
    data: &PreprocessingData<'_>,
    state: &PackState,
    emitted: &[StructId],
) -> eyre::Result<Vec<GeneratedFile>> {
    let fmt_config = fmt_config(data.root_dir)?;
    // The tests of each source, in the order the structs are declared.
    let mut by_source: BTreeMap<PathBuf, Vec<TestCase>> = BTreeMap::new();
    for &id in emitted {
        let struct_def = ctx.hir.strukt(id);
        let key = MacroKey::from_span(ctx, struct_def.source, struct_def.span)?;
        let Some(record) = state.get(key) else {
            continue;
        };
        match test_case(ctx, id, record) {
            Ok(case) => {
                let source = real_path(ctx, struct_def.source)?;
                by_source.entry(source).or_default().push(case);
            }
            Err(reason) => eprintln!("warning: no fuzz test for `{}`: {reason}", struct_def.name),
        }
    }

    let mut files: BTreeMap<PathBuf, GeneratedFile> = BTreeMap::new();
    for (source, cases) in by_source {
        let dir = output_dir(data, &source);
        let stem = source
            .file_stem()
            .and_then(|stem| stem.to_str())
            .ok_or_else(|| eyre::eyre!("`{}` has no file name", source.display()))?;
        let path = dir.join(format!("{stem}.fuzz.t.sol"));
        // Every name in the file is built from the identifier, so two structs may not share one.
        let mut idents = BTreeSet::new();
        for case in &cases {
            eyre::ensure!(
                idents.insert(case.ident.as_str()),
                "two structs in `{}` would get the same test names (`{}`); give one of them a \
                 different `name` on `#[pack]`",
                source.display(),
                case.ident
            );
        }
        let text = format(render(&dir, &contract_stem(stem), &cases), &fmt_config);
        eyre::ensure!(
            files
                .insert(path.clone(), GeneratedFile { path, text })
                .is_none(),
            "two sources would generate the same test file for `{stem}`; rename one of them"
        );
    }
    Ok(files.into_values().collect())
}

/// The real path of `source`.
fn real_path(ctx: &Gcx, source: SourceId) -> eyre::Result<PathBuf> {
    ctx.sources
        .get(source)
        .and_then(|source| source.file.name.as_real())
        .map(Path::to_path_buf)
        .ok_or_else(|| eyre::eyre!("no real path for {source:?}"))
}

/// The directory the tests of `source` go in: `tests/generated` in the profile's source directory.
fn output_dir(data: &PreprocessingData<'_>, source: &Path) -> PathBuf {
    // The source directory is relative to the project root, and the sources are keyed by paths
    // that either include the root or are relative to where the rules run from.
    let rooted = data.root_dir.join(data.src_dir);
    let base = [rooted.as_path(), data.src_dir]
        .into_iter()
        .find(|base| source.starts_with(base))
        .unwrap_or(&rooted);
    base.join("tests").join("generated")
}

/// The `[fmt]` section of the project's `foundry.toml`, which is what `reforge fmt` formats with.
/// A project with no `foundry.toml`, or none with a `[fmt]` section, gets the defaults.
///
/// A key the formatter does not know is skipped, as `forge` does with a warning, and a value that
/// cannot be read is an error: falling back to the defaults would make the generated files fail
/// the very check they are formatted for.
fn fmt_config(root: &Path) -> eyre::Result<FormatterConfig> {
    let path = root.join("foundry.toml");
    let Ok(text) = std::fs::read_to_string(&path) else {
        return Ok(FormatterConfig::default());
    };
    let mut table: toml::Table = text
        .parse()
        .map_err(|e| eyre::eyre!("cannot read {}: {e}", path.display()))?;
    let Some(toml::Value::Table(section)) = table.remove("fmt") else {
        return Ok(FormatterConfig::default());
    };

    let mut merged = toml::Table::try_from(FormatterConfig::default())?;
    for (key, value) in section {
        if merged.contains_key(&key) {
            merged.insert(key, value);
        }
    }
    toml::Value::Table(merged)
        .try_into()
        .map_err(|e| eyre::eyre!("invalid [fmt] in {}: {e}", path.display()))
}

/// `text`, formatted the way `reforge fmt` would, so that the generated files pass its check. Text
/// that cannot be formatted is left as it is.
fn format(text: String, config: &FormatterConfig) -> String {
    forge_fmt::format(&text, config.clone())
        .into_ok()
        .unwrap_or(text)
}

/// A file stem as part of a contract name: everything that is not a letter or a digit is dropped,
/// underscores included, so that the name is CapWords.
fn contract_stem(stem: &str) -> String {
    stem.chars().filter(char::is_ascii_alphanumeric).collect()
}

/// Plans the test of struct `id`, or says why it cannot have one.
fn test_case(ctx: &Gcx, id: StructId, record: &ItemRecord) -> Result<TestCase, String> {
    let struct_def = ctx.hir.strukt(id);
    let (Some(pack), Some(unpack)) = (&record.pack, &record.unpack) else {
        return Err("it lacks `pack` or `unpack`".to_string());
    };
    let source = real_path(ctx, struct_def.source).map_err(|e| e.to_string())?;

    // Functions at file level sit in the struct's own file, and the ones in a library in the
    // file of that library. Only a library can be called from outside, since the functions are
    // `internal`.
    let callable = |contract: Option<ContractId>, name: String| -> Result<Callable, String> {
        match contract {
            Some(id) => {
                let library = ctx.hir.contract(id);
                if library.kind != ContractKind::Library {
                    return Err(format!(
                        "`{name}` is in `{}`, which is not a library, so a test cannot call it",
                        library.name
                    ));
                }
                Ok(Callable {
                    library: Some(library.name.to_string()),
                    name,
                    import: Import {
                        source: real_path(ctx, library.source).map_err(|e| e.to_string())?,
                        symbol: library.name.to_string(),
                    },
                })
            }
            None => Ok(Callable {
                library: None,
                import: Import {
                    source: source.clone(),
                    symbol: name.clone(),
                },
                name,
            }),
        }
    };
    let factory = callable(pack.contract, fuzz_fn_name(&pack.fn_name))?;
    let pack_fn = callable(pack.contract, pack.fn_name.clone())?;
    let unpack_fn = callable(unpack.contract, unpack.fn_name.clone())?;

    // The struct is imported by the library it is declared in, if it is in one.
    let type_import = match struct_def.contract {
        Some(id) => {
            let library = ctx.hir.contract(id);
            Import {
                source: real_path(ctx, library.source).map_err(|e| e.to_string())?,
                symbol: library.name.to_string(),
            }
        }
        None => Import {
            source: source.clone(),
            symbol: struct_def.name.to_string(),
        },
    };
    let type_name =
        qualified_type_name_at(ctx, struct_def.name.as_str(), struct_def.contract, None);

    // Joined without underscores, so that every name built from it is mixedCase.
    let stem = pack.fn_name.strip_prefix("pack").unwrap_or(&pack.fn_name);
    let mut stem_chars = stem.chars();
    let stem: String = stem_chars
        .next()
        .map(|first| first.to_ascii_uppercase())
        .into_iter()
        .chain(stem_chars)
        .filter(|c| *c != '_')
        .collect();
    let ident = match &pack_fn.library {
        Some(library) => format!("{library}{stem}"),
        None => stem,
    };
    let exact = (0..struct_def.fields.len()).all(|index| {
        [pack, unpack].iter().all(|generated| {
            generated
                .fields
                .get(index)
                .is_none_or(|field| field.mode != FieldMode::Skipped)
        })
    });

    Ok(TestCase {
        ident,
        type_name,
        type_import,
        factory,
        pack: pack_fn,
        unpack: unpack_fn,
        exact,
    })
}

/// The path to import `target` by, from a file in directory `from`.
fn relative_import(from: &Path, target: &Path) -> String {
    let from: Vec<_> = from.components().collect();
    let target: Vec<_> = target.components().collect();
    let shared = from.iter().zip(&target).take_while(|(a, b)| a == b).count();
    let mut parts: Vec<String> = vec!["..".to_string(); from.len() - shared];
    parts.extend(target[shared..].iter().filter_map(|part| match part {
        Component::Normal(part) => Some(part.to_string_lossy().into_owned()),
        _ => None,
    }));
    if parts.first().is_none_or(|first| first != "..") {
        parts.insert(0, ".".to_string());
    }
    parts.join("/")
}

/// The text of the test file for `cases`, which goes in directory `dir`. `name` makes the names of
/// its two contracts.
fn render(dir: &Path, name: &str, cases: &[TestCase]) -> String {
    let mut imports: BTreeMap<&Path, BTreeSet<&str>> = BTreeMap::new();
    for case in cases {
        for import in [
            &case.type_import,
            &case.factory.import,
            &case.pack.import,
            &case.unpack.import,
        ] {
            imports
                .entry(&import.source)
                .or_default()
                .insert(&import.symbol);
        }
    }

    let mut out = String::new();
    out.push_str(
        "// (c) 2026, Ava Labs, Inc. All rights reserved.\n\
         // See the file LICENSE for licensing terms.\n\
         // SPDX-License-Identifier: LicenseRef-Ecosystem\n\
         // Code generated by icm-macros. DO NOT EDIT.\n\
         pragma solidity ^0.8.30;\n\n\
         import {Test} from \"@forge-std/Test.sol\";\n",
    );
    for (source, symbols) in &imports {
        let symbols = symbols.iter().copied().collect::<Vec<_>>().join(", ");
        let _ = writeln!(
            out,
            "import {{{symbols}}} from \"{}\";",
            relative_import(dir, source)
        );
    }

    let _ = write!(
        out,
        "\n/// Calls `pack` and `unpack` from outside, so that `calldata` can be passed and the bytes\n\
         /// are copied on the way in.\n\
         contract {name}FuzzHarness {{"
    );
    // The functions that read the chain come before the ones that do not, as `solhint` orders them.
    for case in cases {
        let TestCase {
            ident,
            type_name,
            factory,
            pack,
            ..
        } = case;
        let (factory, pack) = (factory.path(), pack.path());
        let _ = write!(
            out,
            "\n    /// Builds the value of `seed` and checks that it packs and unpacks, reverting if it does\n\
             \x20   /// not. It is its own call so that the memory it uses is freed when it returns, which\n\
             \x20   /// is what lets `setUp` try many seeds.\n\
             \x20   function fixture{ident}(uint256 seed) external view returns (bytes memory) {{\n\
             \x20       ({type_name} memory built,) = {factory}(seed);\n\
             \x20       this.callUnpack{ident}({pack}(built));\n\
             \x20       return abi.encode(built);\n\
             \x20   }}\n"
        );
    }
    for case in cases {
        let TestCase {
            ident,
            type_name,
            pack,
            unpack,
            ..
        } = case;
        let (pack, unpack) = (pack.path(), unpack.path());
        let _ = write!(
            out,
            "\n    function callPack{ident}({type_name} memory value)\n\
             \x20       external\n\
             \x20       pure\n\
             \x20       returns (bytes memory)\n\
             \x20   {{\n\
             \x20       return {pack}(value);\n\
             \x20   }}\n\
             \n\
             \x20   function callUnpack{ident}(bytes calldata data)\n\
             \x20       external\n\
             \x20       pure\n\
             \x20       returns (uint256, {type_name} memory)\n\
             \x20   {{\n\
             \x20       return {unpack}(data);\n\
             \x20   }}\n"
        );
    }
    out.push_str("}\n");

    let _ = write!(
        out,
        "\n/// Round trip tests for every struct that has both `pack` and `unpack`.\n\
         ///\n\
         /// `setUp` tries seeds with each struct's factory and keeps the ones whose value pack and\n\
         /// unpack accept, so a test only ever runs on a value that is accepted. Every run is then a\n\
         /// complete round trip. The value is rebuilt from its seed with gas metering paused, so the\n\
         /// gas of a test is the gas of `pack`, `unpack` and the checks.\n\
         contract {name}FuzzTest is Test {{\n\
         \x20   /// How many seeds `setUp` tries for each struct.\n\
         \x20   uint256 public constant FIXTURE_ATTEMPTS = {FIXTURE_ATTEMPTS};\n\
         \n\
         \x20   {name}FuzzHarness internal _harness = new {name}FuzzHarness();\n\
         \n\
         \x20   /// The seeds that gave a value `setUp` found accepted, by the name of the struct.\n\
         \x20   mapping(string => uint256[]) internal _seeds;\n\
         \n\
         \x20   error NoAcceptedSeed(string name);\n"
    );
    out.push_str(&render_set_up(cases));
    for case in cases {
        out.push_str(&render_test(case));
    }
    out.push_str(
        "\n    /// A revert with no data comes from a generated `assert` that rejects the value, which\n\
         \x20   /// `setUp` skips. Any other revert is a real failure and is passed on.\n\
         \x20   function _skipRejection(bytes memory reason) internal pure {\n\
         \x20       if (reason.length != 0) {\n\
         \x20           // solhint-disable-next-line no-inline-assembly\n\
         \x20           assembly (\"memory-safe\") {\n\
         \x20               revert(add(reason, 0x20), mload(reason))\n\
         \x20           }\n\
         \x20       }\n\
         \x20   }\n\
         }\n",
    );
    out
}

/// How many seeds `setUp` tries for each struct.
const FIXTURE_ATTEMPTS: usize = 256;

/// `setUp`, which builds the fixtures of every struct: the values that packing and unpacking
/// accept. A struct with none is a failure, since nothing would be profiled for it.
fn render_set_up(cases: &[TestCase]) -> String {
    let mut out = String::from("\n    function setUp() public {");
    for (index, case) in cases.iter().enumerate() {
        let TestCase {
            ident, type_name, ..
        } = case;
        if index > 0 {
            out.push('\n');
        }
        let _ = write!(
            out,
            "\n        for (uint256 seed; seed < FIXTURE_ATTEMPTS; ++seed) {{\n\
             \x20           try _harness.fixture{ident}(seed) returns (bytes memory) {{\n\
             \x20               _seeds[\"{type_name}\"].push(seed);\n\
             \x20           }} catch (bytes memory reason) {{\n\
             \x20               _skipRejection(reason);\n\
             \x20           }}\n\
             \x20       }}\n\
             \x20       if (_seeds[\"{type_name}\"].length == 0) {{\n\
             \x20           revert NoAcceptedSeed(\"{type_name}\");\n\
             \x20       }}"
        );
    }
    out.push_str("\n    }\n");
    out
}

/// The test of one struct. The fuzzer picks one of the seeds that `setUp` found accepted, so
/// nothing is discarded and the run is the round trip and nothing else.
fn render_test(case: &TestCase) -> String {
    let TestCase {
        ident,
        type_name,
        exact,
        ..
    } = case;
    let mut out = format!(
        "\n    function testFuzzRoundTrip{ident}(uint256 pick) public {{\n\
         \x20       // Rebuilding the value is not what is being measured.\n\
         \x20       vm.pauseGasMetering();\n\
         \x20       uint256[] storage seeds = _seeds[\"{type_name}\"];\n\
         \x20       bytes memory fixture = _harness.fixture{ident}(seeds[pick % seeds.length]);\n\
         \x20       {type_name} memory built = abi.decode(fixture, ({type_name}));\n\
         \x20       vm.resumeGasMetering();\n\
         \n\
         \x20       bytes memory packed = _harness.callPack{ident}(built);\n\
         \x20       (uint256 read, {type_name} memory unpacked) = _harness.callUnpack{ident}(packed);\n\
         \n\
         \x20       assertEq(read, packed.length);\n\
         \x20       assertEq(_harness.callPack{ident}(unpacked), packed);\n"
    );
    if *exact {
        out.push_str(
            "        assertEq(keccak256(abi.encode(unpacked)), keccak256(abi.encode(built)));\n",
        );
    }
    out.push_str("    }\n");
    out
}

/// Brings the file in line with `file`: in the compile set, and on disk, except in the unit tests.
fn sync(data: &mut PreprocessingData<'_>, file: &GeneratedFile) -> eyre::Result<()> {
    match data.input.get(&file.path) {
        Some(current) => {
            let current = current.content.as_str();
            if current != file.text {
                let end = current.len();
                // `replace` leaves an empty range alone, so an empty file is filled by inserting.
                let entry = data
                    .entry(&file.path, &file.text)
                    .ok_or_else(|| {
                        eyre::eyre!("{} is not in the compile set", file.path.display())
                    })?
                    .with("fuzz", None);
                if end == 0 {
                    entry.insert(OriginalOffset::new(0))?;
                } else {
                    entry.replace(OriginalOffset::new(0)..OriginalOffset::new(end))?;
                }
            }
        }
        None => {
            data.input
                .insert(file.path.clone(), Source::new(file.text.clone()));
        }
    }

    // The unit tests run on fixtures and compare the expanded text with `expected`. A file written
    // into a fixture would be loaded by the next run, so they leave the disk alone.
    if !cfg!(test)
        && std::fs::read_to_string(&file.path).ok().as_deref() != Some(file.text.as_str())
    {
        if let Some(parent) = file.path.parent() {
            std::fs::create_dir_all(parent)?;
        }
        std::fs::write(&file.path, &file.text)?;
        eprintln!("note: updated generated tests in {}", file.path.display());
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn relative_imports() {
        let dir = Path::new("icm-contracts/common/tests/generated");
        assert_eq!(
            relative_import(dir, Path::new("icm-contracts/common/ICM.sol")),
            "../../ICM.sol"
        );
        assert_eq!(
            relative_import(
                dir,
                Path::new("icm-contracts/ethereum/utils/ValidatorSets.sol")
            ),
            "../../../ethereum/utils/ValidatorSets.sol"
        );
        assert_eq!(
            relative_import(
                Path::new("src/tests/generated"),
                Path::new("src/tests/generated/Other.sol")
            ),
            "./Other.sol"
        );
    }

    /// The repo's own `foundry.toml` has a key this formatter does not know, which must not make
    /// the rest of `[fmt]` be ignored.
    #[test]
    fn reads_the_repo_fmt_config() {
        let config = fmt_config(Path::new("..")).expect("the repo's [fmt] is valid");
        assert_eq!(config.line_length, 100);
        assert!(!config.bracket_spacing);
        assert_eq!(
            config.multiline_func_header,
            forge_fmt::MultilineFuncHeaderStyle::ParamsAlways
        );
    }

    #[test]
    fn a_project_without_fmt_config_gets_the_defaults() {
        let config = fmt_config(Path::new("no/such/dir")).unwrap();
        assert_eq!(config, FormatterConfig::default());
    }

    #[test]
    fn contract_stems_are_identifiers() {
        assert_eq!(contract_stem("ICM"), "ICM");
        assert_eq!(contract_stem("Round-Trip.v2"), "RoundTripv2");
        assert_eq!(contract_stem("Round_Trip"), "RoundTrip");
    }
}
