package serviceinput

// ServiceReserve is the minimum free space in bytes retained on the
// evidence filesystem. Each write also needs room for its incoming batch.
const ServiceReserve = 512 << 20
