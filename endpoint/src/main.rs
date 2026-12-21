fn main() {
    if let Err(error) = bluesoc_endpoint::main_entry() {
        eprintln!("error: {error}");
        std::process::exit(2);
    }
}
