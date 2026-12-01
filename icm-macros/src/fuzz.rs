//! This contains the macro definitions for deriving fuzz factories on Solidity structs.
//!
//! A factory builds one valid value of a struct from a seed, for use by fuzz tests. Deriving it is
//! automatic for every struct that has both `#[pack]` and `#[unpack]`, so there is no annotation
//! on the struct itself. The one annotation is on a field:
//!
//! `#[fuzz(method = "name")]`: the field's value is built by calling the hand-written factory
//! `name` instead of generated code. This is for a type the derived factory has no way to build
//! itself, such as a struct that has no macros of its own. The function takes the stream state
//! and returns the value and the advanced state, exactly like a generated factory:
//! `function name(uint256 next) pure returns (T memory value, uint256 next)`.

// Nothing calls the builder yet: the factories are still being written.
#[allow(dead_code)]
mod builder;
mod hooks;

use reforge::PreprocessingData;
use solar::sema::Gcx;

use crate::orchestrator::PackState;

pub use hooks::FieldArgs;

/// Reads the `#[fuzz(...)]` annotations of every struct and records them in `state`. A struct
/// whose fields carry none is not recorded.
pub fn record_fuzz_annotations(
    ctx: &Gcx,
    data: &mut PreprocessingData<'_>,
    state: &mut PackState,
) -> foundry_compilers::error::Result<()> {
    for struct_def in ctx.hir.structs() {
        let fields = hooks::parse_fields(ctx, struct_def, data)
            .map_err(foundry_compilers::error::SolcError::msg)?;
        if fields.iter().any(|field| *field != FieldArgs::default()) {
            state.record_fuzz(ctx, struct_def, fields)?;
        }
    }
    Ok(())
}
