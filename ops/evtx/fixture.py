"""One original Sysmon-style EVTX record for the offline tests. No host log data."""
from struct import pack, pack_into
from zlib import crc32


def sample():
    header = bytearray(4096)
    pack_into("<8sQQQIHHHH", header, 0, b"ElfFile", 0, 0, 2, 128, 1, 3, 4096, 1)
    pack_into("<I", header, 124, crc32(header[:120]))
    chunk = bytearray(65536)
    event = bytearray(24)
    event.extend(b"\x0f\x01\x01\x00")
    names = {}

    def write(fmt, *args):
        event.extend(pack("<" + fmt, *args))

    def name(key):
        if key in names:
            write("I", names[key])
            return
        offset = 512 + len(event) + 4
        names[key] = offset
        h = 0
        for c in key:
            h = (h * 37 + ord(c)) & 65535
        slot = 128 + (h % 64) * 4
        previous = int.from_bytes(chunk[slot:slot + 4], "little")
        pack_into("<I", chunk, slot, offset)
        write("IIHH", offset, previous, h, len(key))
        event.extend((key + "\0").encode("utf-16le"))

    def value(text):
        write("BBH", 5, 1, len(text))
        event.extend(text.encode("utf-16le"))

    def element(key, text=None, attr=None, children=()):
        pos = len(event)
        write("BI", 0x41 if attr else 1, 0)
        name(key)
        if attr:
            first = len(event)
            write("IB", 0, 6)
            name(attr[0])
            value(attr[1])
            pack_into("<I", event, first, len(event) - first - 4)
        write("B", 2)
        if text:
            value(text)
        for child in children:
            element(*child)
        write("B", 4)
        pack_into("<I", event, pos + 1, len(event) - pos - 5)

    system = [
        ("Provider", None, ("Name", "Microsoft-Windows-Sysmon")),
        ("EventID", "1"),
        ("EventRecordID", "1"),
        ("TimeCreated", None, ("SystemTime", "2026-03-10T09:00:40.0000000Z")),
        ("Computer", "TRAINING-EVTX"),
    ]
    fields = {
        "User": "demo-analyst",
        "Image": r"C:\Lab\LedgerExport.exe",
        "ParentImage": r"C:\Lab\SheetViewer.exe",
        "ProcessGuid": "{B2222222-2222-4222-8222-222222222222}",
        "ParentProcessGuid": "{A1111111-1111-4111-8111-111111111111}",
    }
    data = [("Data", v, ("Name", k)) for k, v in fields.items()]
    element("Event", children=[("System", None, None, system), ("EventData", None, None, data)])
    event.append(0)
    event.extend(bytes(-(len(event) + 4) % 8))
    write("I", len(event) + 4)
    pack_into("<IIQQ", event, 0, 0x2a2a, len(event), 1, (11644473600 + 1773133240) * 10000000)
    chunk[512:512 + len(event)] = event
    pack_into("<8sQQQQIIII", chunk, 0, b"ElfChnk", 1, 1, 1, 1, 128, 512, 512 + len(event), crc32(event))
    pack_into("<I", chunk, 124, crc32(chunk[:120] + chunk[128:512]))
    return bytes(header + chunk)


if __name__ == "__main__":
    import argparse
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output")
    args = parser.parse_args()
    with open(args.output, "xb") as stream:
        stream.write(sample())
