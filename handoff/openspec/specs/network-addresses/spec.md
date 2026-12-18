# network-addresses Specification

## Purpose

Define how callers represent, parse, format, compare, and obtain IP addresses and endpoints after successful runtime startup. An endpoint has an address family, an address value, and a numeric port.

Requirements for operations on IPv6 endpoint values, including full parsing, formatting, comparison, copying, family conversion, port access, and interface queries, apply when IPv6 endpoint support is enabled. Numeric address conversion, split-only parsing, and host lookup may support IPv6 independently of that setting.

## Requirements

### Requirement: Numeric address parsing

The library SHALL parse ordinary dotted-decimal IPv4 text for the IPv4 family and, where numeric IPv6 conversion is supported, valid IPv6 text as defined by RFC 4291 §2.2 for the IPv6 family. The resulting address value SHALL correspond to the supplied text.

#### Scenario: Equivalent IPv6 spellings

- **GIVEN** numeric IPv6 conversion is supported
- **WHEN** the caller parses `2001:0DB8:0000:0000:0000:0000:0000:0007` and `2001:db8::7` as IPv6
- **THEN** both operations SHALL succeed and return the same address value

#### Scenario: Mixed IPv6 spelling

- **GIVEN** numeric IPv6 conversion is supported
- **WHEN** the caller parses `::ffff:192.0.2.7` and `::ffff:c000:207` as IPv6
- **THEN** both operations SHALL succeed and return the same address value

#### Scenario: Dotted-decimal IPv4 spelling

- **WHEN** the caller parses `192.0.2.7` as IPv4
- **THEN** the operation SHALL return the IPv4 address with octets 192, 0, 2, and 7

#### Scenario: Broadcast is a valid IPv4 address

- **WHEN** the caller parses `255.255.255.255` using numeric IPv4 conversion that reports success or failure
- **THEN** the operation SHALL report success and return the IPv4 all-ones broadcast address

### Requirement: Numeric address byte order

Where numeric conversion exposes binary address bytes, those bytes SHALL be in network order, consistent with RFC 3493 §6.3.

#### Scenario: IPv4 bytes match address order

- **WHEN** the caller parses `192.0.2.7` through numeric IPv4 conversion that exposes bytes
- **THEN** the bytes SHALL be `c0 00 02 07` in that order

### Requirement: Malformed numeric address rejection

The library SHALL report failure for malformed numeric address text in a supported family.

#### Scenario: Out-of-range IPv4 octet

- **WHEN** the caller parses `192.0.2.256` as IPv4
- **THEN** the operation SHALL fail

#### Scenario: Repeated IPv6 compression

- **GIVEN** numeric IPv6 conversion is supported
- **WHEN** the caller parses `2001::db8::7` as IPv6
- **THEN** the operation SHALL fail

### Requirement: Numeric address rendering

The library SHALL render numeric address text without a port that parses back to the same address value when decoded in its original family. RFC 5952 §§4–5 recommends an IPv6 rendering convention. The round-trip contract is expressed in terms of address value.

#### Scenario: Address text round trip

- **GIVEN** the IPv4 address `192.0.2.7` or the IPv6 address `2001:db8::7` in a profile supporting numeric IPv6 conversion
- **WHEN** the caller renders the address as numeric text and parses that text in the original family
- **THEN** the parsed address SHALL equal the original address value

### Requirement: Endpoint family inference

When the caller leaves the family unspecified, full endpoint parsing SHALL infer IPv4 for ordinary dotted-decimal IPv4 text and IPv6 for a valid IPv6 literal when IPv6 endpoint support is enabled. A hostname that the local resolver supplies as IPv4 only SHALL produce an IPv4 endpoint.

#### Scenario: Inferred numeric families

- **GIVEN** IPv6 endpoint support is enabled
- **WHEN** the caller parses `192.0.2.7:80` and `[2001:db8::7]:80` with family inference
- **THEN** the first result SHALL be the IPv4 address `192.0.2.7` with port 80
- **AND** the second result SHALL be the IPv6 address `2001:db8::7` with port 80

#### Scenario: Inferred family for a local hostname

- **GIVEN** the local resolver resolves `address-fixture.localhost` only to `127.0.0.1`
- **WHEN** the caller parses `address-fixture.localhost:80` with family inference
- **THEN** the result SHALL be the IPv4 address `127.0.0.1` with port 80

### Requirement: Explicit IPv4 rejects bracketed IPv6 endpoints

Full endpoint parsing with the family explicitly set to IPv4 SHALL reject a bracketed IPv6 endpoint.

#### Scenario: Bracketed IPv6 with the family forced to IPv4

- **GIVEN** IPv6 endpoint support is enabled
- **WHEN** the caller parses `[2001:db8::7]:80` with IPv4 selected explicitly
- **THEN** the operation SHALL fail

### Requirement: Default endpoint port

Full endpoint parsing SHALL assign port zero to supported dotted-decimal IPv4 and bracketed IPv6 endpoint forms with an omitted or empty port.

#### Scenario: Omitted and empty ports

- **GIVEN** IPv6 endpoint support is enabled for the IPv6 cases
- **WHEN** the caller parses each of `192.0.2.7`, `192.0.2.7:`, `[2001:db8::7]`, and `[2001:db8::7]:`
- **THEN** each result SHALL have the address specified in the input and port zero

### Requirement: Wildcard endpoint forms

With family inference, full endpoint parsing of an empty host followed by a port delimiter SHALL return the IPv4 wildcard and the specified port, defaulting to zero for an empty port. With IPv6 endpoint support enabled, a bracketed IPv6 wildcard followed by an explicit port SHALL return the IPv6 wildcard and that port.

#### Scenario: Empty IPv4 host with family inference

- **WHEN** the caller parses `:80` and `:` with family inference
- **THEN** both results SHALL have the IPv4 wildcard address `0.0.0.0`
- **AND** the ports SHALL be 80 and zero, respectively

#### Scenario: Bracketed IPv6 wildcard

- **GIVEN** IPv6 endpoint support is enabled
- **WHEN** the caller parses `[::]:80`
- **THEN** the result SHALL have the IPv6 wildcard address `::` and port 80

### Requirement: Decimal endpoint ports

The port domain SHALL be the integers 0 through 65535 inclusive. Both parsers SHALL interpret a field of one to five decimal digits in that range by its decimal value, including leading zeros. This applies to `<IPv4-or-host>:<port>` with family inference or explicit IPv4 and `[<IPv6>]:<port>` with family inference or explicit IPv6. Overflow-sized strings are outside this compatibility contract.

#### Scenario: Port bounds and leading zeros

- **GIVEN** IPv6 endpoint support is enabled for the full parser in the IPv6 cases
- **WHEN** the caller uses each parser with `192.0.2.7` and `[2001:db8::7]`, appending each of `:0`, `:00080`, and `:65535`
- **THEN** the returned ports SHALL be zero, 80, and 65535, respectively

### Requirement: Invalid endpoint port forms

Both parsers SHALL reject the port field `65536`, signed decimal ports, ports with leading or trailing whitespace, and service names used as ports. This applies to `<IPv4-or-host>:<port>` with family inference or explicit IPv4 and `[<IPv6>]:<port>` with family inference or explicit IPv6.

#### Scenario: Invalid unambiguous ports

- **GIVEN** IPv6 endpoint support is enabled for the full parser in the IPv6 cases
- **WHEN** the caller uses each parser with `192.0.2.7` and `[2001:db8::7]`, appending each of `:65536`, `:+80`, `:-80`, `: 80`, `:80 `, and `:http`
- **THEN** each operation SHALL fail

### Requirement: IPv6 endpoint port disambiguation

A complete unbracketed IPv6 literal SHALL be interpreted as the entire host with port zero by split-only parsing and, when IPv6 endpoint support is enabled, by full parsing. Brackets SHALL allow an explicit port to be supplied outside the IPv6 host, consistent with RFC 5952 §6.

#### Scenario: Bare IPv6 with a decimal-looking last group

- **GIVEN** IPv6 endpoint support is enabled for the full parser
- **WHEN** the caller parses `2001:db8::7:443` using both endpoint parsing operations
- **THEN** the split-only parser SHALL return host text `2001:db8::7:443` and port zero
- **AND** the full parser SHALL return that IPv6 address value with port zero

#### Scenario: IPv6 with an explicit port

- **GIVEN** IPv6 endpoint support is enabled for the full parser
- **WHEN** the caller parses `[2001:db8::7]:443` using both endpoint parsing operations
- **THEN** the split-only parser SHALL return host text `2001:db8::7` and port 443
- **AND** the full parser SHALL return that IPv6 address value with port 443

### Requirement: Unbracketed IPv6 wildcard compatibility

With IPv6 endpoint support enabled and family inference selected, the full parser SHALL accept the documented compatibility forms `:::80` and `:::` as IPv6 wildcard endpoints with port 80 and zero, respectively.

#### Scenario: Legacy IPv6 wildcard and port

- **GIVEN** IPv6 endpoint support is enabled
- **WHEN** the caller uses the full parser on `:::80` with family inference
- **THEN** the result SHALL have IPv6 family, wildcard address `::`, and port 80

#### Scenario: Legacy IPv6 wildcard with an empty port

- **GIVEN** IPv6 endpoint support is enabled
- **WHEN** the caller uses the full parser on `:::` with family inference
- **THEN** the result SHALL have IPv6 family, wildcard address `::`, and port zero

### Requirement: Unmatched opening bracket rejection

Endpoint parsing SHALL report failure when an opening host bracket has no closing bracket.

#### Scenario: Unterminated bracketed IPv6 host

- **GIVEN** IPv6 endpoint support is enabled for the full parser
- **WHEN** the caller parses `[2001:db8::7` using either endpoint parsing operation
- **THEN** the operation SHALL fail

### Requirement: Endpoint syntax splitting

The split-only parser SHALL return host text, family, and port for supported endpoint syntax independently of numeric conversion or host resolution. Brackets that delimit an IPv6 host SHALL be excluded from the returned host text.

#### Scenario: Host text can be returned without resolution

- **GIVEN** `address-fixture.invalid` is unavailable from the local resolver
- **WHEN** the caller splits `address-fixture.invalid:80` with family inference
- **THEN** the result SHALL contain host text `address-fixture.invalid`, IPv4 family, and port 80

#### Scenario: Bracketed IPv6 split

- **WHEN** the caller splits `[2001:db8::7]:80`
- **THEN** the result SHALL contain host text `2001:db8::7`, IPv6 family, and port 80

#### Scenario: Bracketed link-local IPv6 split with numeric zone

- **GIVEN** the platform and split-only parser support numeric IPv6 zone suffixes for the link-local literal
- **WHEN** the caller splits `[fe80::1%1]:80`
- **THEN** the result SHALL contain host text `fe80::1%1`, IPv6 family, and port 80

### Requirement: Full endpoint host conversion

Except for supported wildcard forms, the full parser SHALL return an endpoint only if the host text can be converted or resolved to an address in the selected or inferred family.

#### Scenario: Unresolvable endpoint host

- **GIVEN** `address-fixture.invalid` is unavailable from the local resolver
- **WHEN** the caller uses the full parser on `address-fixture.invalid:80`
- **THEN** the operation SHALL fail

### Requirement: Numeric IPv6 zone parsing

In a profile supporting numeric IPv6 zones, full parsing of a bracketed link-local endpoint SHALL retain the numeric zone separately from the IPv6 address bits, consistent with RFC 4007 §11.

#### Scenario: Link-local address with an explicit zone and port

- **GIVEN** IPv6 endpoint parsing is enabled and the platform supports numeric zone 1 for the link-local literal
- **WHEN** the caller fully parses `[fe80::1%1]:80`
- **THEN** the result SHALL have IPv6 family, address `fe80::1`, zone identifier 1, and port 80

### Requirement: Endpoint rendering options

Endpoint rendering SHALL permit the caller to select port output and IPv6 host brackets independently. Selecting port output SHALL append a colon and the decimal port, including zero. Selecting brackets SHALL enclose the IPv6 host alone and SHALL leave IPv4 output unchanged.

#### Scenario: Independent IPv6 port and bracket choices

- **GIVEN** IPv6 endpoint rendering is supported and the endpoint has address `2001:db8::7` and port zero
- **WHEN** the caller renders it with port output only, with brackets only, and with both options
- **THEN** the first rendering SHALL use an unbracketed IPv6 host followed by `:0`
- **AND** the second rendering SHALL consist of the IPv6 host enclosed in brackets
- **AND** the third rendering SHALL enclose the IPv6 host in brackets followed by `:0`

#### Scenario: IPv4 output is unaffected by brackets

- **GIVEN** the IPv4 endpoint with address `192.0.2.7` and port zero
- **WHEN** the caller renders it with port output enabled, both with and without the bracket option
- **THEN** both renderings SHALL be `192.0.2.7:0`

### Requirement: Endpoint text round trip

Rendering an IPv4 endpoint with port output or an unscoped IPv6 endpoint with both port output and brackets SHALL produce text that the full parser accepts in a profile supporting that endpoint family, preserving the family, address value, and port.

A formatter may omit the zone from scoped IPv6 text. Preserving an IPv6 zone through rendering and parsing is outside this round-trip contract.

#### Scenario: Unambiguous endpoint rendering

- **GIVEN** a supported IPv4 endpoint for `192.0.2.7` and a supported unscoped IPv6 endpoint for `2001:db8::7`, each with port 443
- **WHEN** the caller renders the IPv4 endpoint with port output and the IPv6 endpoint with port output and brackets, then fully parses each rendered text
- **THEN** the family, address value, and port SHALL be preserved for each endpoint

### Requirement: Address rendering into caller storage

For numeric address and endpoint rendering interfaces that write NUL-terminated text into caller storage, capacity equal to the rendered byte length plus one SHALL suffice for the complete text and NUL terminator. Storage beyond the supplied capacity SHALL retain its prior contents.

#### Scenario: Exact capacity for numeric text and endpoint text

- **GIVEN** addresses `192.0.2.7` and `2001:db8::7` and endpoints `192.0.2.7:80` and `[2001:db8::7]:80` in a profile that supports these operations for both families
- **AND** each text byte length has been measured using the same renderer and options with ample capacity
- **WHEN** the caller renders each value into storage with declared capacity equal to its measured text byte length plus one and with a guard byte immediately beyond that capacity
- **THEN** the storage SHALL contain the complete rendered text followed by a NUL byte
- **AND** the guard byte SHALL retain its prior value

### Requirement: Disabled IPv6 endpoint parsing

When IPv6 endpoint support is disabled, full IPv6 endpoint parsing SHALL fail. Successful split-only parsing or numeric IPv6 conversion SHALL be independent of that endpoint support setting where those operations support IPv6.

#### Scenario: Text and numeric IPv6 support without endpoint support

- **GIVEN** a profile with IPv6 endpoint support disabled and IPv6 split-only and numeric conversion available
- **WHEN** the caller fully parses `[2001:db8::7]:80`, splits it, and parses `2001:db8::7` numerically as IPv6
- **THEN** full endpoint parsing SHALL fail
- **AND** splitting SHALL return host text `2001:db8::7`, IPv6 family, and port 80
- **AND** numeric conversion SHALL yield the IPv6 address value `2001:db8::7`

### Requirement: Endpoint comparison

Endpoint comparison SHALL distinguish different families, address values, or numeric ports. Endpoints without scope or flow values SHALL compare equal when their family, address value, and port match. Within one family, unscoped endpoints SHALL compare by address value first and by unsigned port when the addresses are equal.

#### Scenario: Address order takes precedence over port order

- **WHEN** the caller compares `192.0.2.7:65535` with `192.0.2.8:0`
- **THEN** the first endpoint SHALL compare less than the second

#### Scenario: Equal addresses compare by unsigned port in both directions

- **GIVEN** IPv6 endpoint support is enabled for the IPv6 cases
- **WHEN** the caller compares endpoints at the same address, using `192.0.2.7` for IPv4 and `2001:db8::7` for IPv6, for port pairs 32767 and 32768 and 32768 and 65535 in both operand orders
- **THEN** each comparison SHALL report that the first endpoint is less when its port is lower and greater when its port is higher

#### Scenario: Native and mapped endpoints belong to distinct families

- **GIVEN** IPv6 endpoint support is enabled
- **WHEN** the caller compares `192.0.2.7:80` with `[::ffff:192.0.2.7]:80`
- **THEN** the comparison SHALL indicate inequality

### Requirement: Address-only copy

Copying only the address value between endpoints of the same family SHALL replace the destination address value and preserve the destination port. For IPv6, the destination scope and flow values SHALL also be preserved when supplied.

#### Scenario: Copy between endpoints with different ports

- **GIVEN** an IPv4 source endpoint with address `192.0.2.7` and port 80 and an IPv4 destination with address `192.0.2.8` and port 443
- **WHEN** the caller copies only the source address into the destination
- **THEN** the destination SHALL have address `192.0.2.7` and port 443

#### Scenario: Copy into an IPv6 endpoint with scope and flow values

- **GIVEN** an IPv6 source with address `2001:db8::7` and a destination with address `2001:db8::8` and populated port, scope, and flow values
- **WHEN** the caller copies only the source address into the destination
- **THEN** the destination SHALL have address `2001:db8::7` and retain its previous port, scope, and flow values

### Requirement: Complete endpoint copy

A complete copy SHALL preserve the source family, address, and port and, for IPv6, any supplied scope and flow values.

#### Scenario: Complete copies of unscoped endpoints

- **GIVEN** the IPv4 endpoint `192.0.2.7:443` and, with IPv6 endpoint support enabled, the unscoped IPv6 endpoint `[2001:db8::7]:443` without flow information, each with a separate initialized copy destination
- **WHEN** the caller makes a complete copy of each endpoint and compares each copy with its source
- **THEN** each copy SHALL have the source family, address, and port
- **AND** each comparison SHALL report equality

#### Scenario: Complete IPv6 copy

- **GIVEN** an IPv6 endpoint with address `2001:db8::7`, port 443, and supplied scope and flow values and a separate initialized copy destination
- **WHEN** the caller makes a complete endpoint copy
- **THEN** the copied endpoint SHALL have identical family, address, port, scope, and flow values

### Requirement: Same-family endpoint conversion

Conversion of an endpoint to its original family SHALL preserve its address and port and, for IPv6, any supplied scope and flow values.

#### Scenario: Conversion to the original family

- **GIVEN** an IPv4 endpoint `192.0.2.7:443` and an IPv6 endpoint with address `2001:db8::7`, port 443, and supplied scope and flow values, each with a separate initialized conversion destination
- **WHEN** the caller converts each endpoint to its original family
- **THEN** each result SHALL retain its original family, address, and port
- **AND** the IPv6 result SHALL retain its scope and flow values

### Requirement: Endpoint conversion with an IPv4-mapping resolver

In the verified host-resolver profile that returns an IPv4-mapped IPv6 address for the numeric IPv4 endpoint, conversion to IPv6 SHALL return that mapped address and preserve the source port. The mapped address follows RFC 4291 §2.5.5.2.

#### Scenario: Mapped IPv6 result retains the source port

- **GIVEN** IPv6 endpoint support is enabled and the host resolver maps the numeric IPv4 address `192.0.2.7` to `::ffff:192.0.2.7` for the conversion request
- **WHEN** the caller converts `192.0.2.7:443` to IPv6
- **THEN** the returned IPv6 endpoint SHALL have address `::ffff:192.0.2.7` and port 443

### Requirement: Endpoint conversion when the target family is unavailable

A host-assisted endpoint conversion SHALL report failure and provide no usable endpoint when the host resolver provides no address in the requested family.

#### Scenario: IPv4 unavailable for IPv6 source endpoints

- **GIVEN** the verified host-resolver profile supplies no IPv4 result for the native IPv6 address `2001:db8::7`, the mapped address `::ffff:192.0.2.7`, or the deprecated compatible address `::192.0.2.7`
- **WHEN** the caller requests IPv4 conversion for an endpoint of each of those IPv6 addresses
- **THEN** each conversion SHALL fail and provide no usable converted endpoint

### Requirement: Synchronous host lookup family selection

Synchronous host lookup SHALL accept an explicit IPv4 or IPv6 family or an unspecified family and return results matching that selection. An unspecified selection SHALL permit either family according to host resolver availability, consistent with RFC 3493 §6.1.

#### Scenario: Unspecified family with dual-family local data

- **GIVEN** a local resolver fixture supplies both `127.0.0.1` and `::1` for `address-fixture.localhost`
- **WHEN** the caller looks up that name with the family unspecified and sufficient capacity
- **THEN** the successful results SHALL include both fixture addresses

#### Scenario: Unspecified family with single-family local data

- **GIVEN** a local resolver fixture supplies only `127.0.0.1` for `address-fixture.localhost`
- **WHEN** the caller looks up that name with the family unspecified
- **THEN** the successful results SHALL contain the available IPv4 address

#### Scenario: Explicit family with dual-family local data

- **GIVEN** a local resolver fixture supplies both `127.0.0.1` and `::1` for `address-fixture.localhost`
- **WHEN** the caller looks up that name with an explicit IPv4 family
- **THEN** the successful results SHALL contain only IPv4 entries

### Requirement: Synchronous host lookup capacity

For a caller-supplied positive result capacity, a successful synchronous host lookup SHALL report at least one result and at most that capacity. The operation SHALL write results only within the supplied result storage up to that capacity.

#### Scenario: Single-entry capacity with additional addresses available

- **GIVEN** a local resolver fixture has multiple matching addresses and the caller supplies capacity one
- **WHEN** the caller performs a synchronous lookup of that fixture
- **THEN** the lookup SHALL return one matching result and report a result count of one
- **AND** storage beyond that entry SHALL retain its prior contents

### Requirement: Synchronous host lookup result retention

A later synchronous host lookup SHALL preserve earlier results held in separate caller-supplied storage.

#### Scenario: Successive numeric loopback queries

- **GIVEN** the local resolver supports numeric IPv4 lookup of `127.0.0.1` and `127.0.0.2`
- **AND** the caller supplies two separate result buffers, each with positive capacity
- **WHEN** the caller looks up `127.0.0.1` and then `127.0.0.2`, writing each result to a different buffer
- **THEN** the first buffer SHALL still contain the original `127.0.0.1` result after the second lookup

### Requirement: Host lookup without a service

Results from a host-only synchronous lookup SHALL have port zero. Result ordering, canonical names, and available families depend on the host resolver.

#### Scenario: Host-only numeric lookup

- **WHEN** the caller looks up the numeric host `127.0.0.1` with capacity for a result
- **THEN** each returned endpoint SHALL have port zero

### Requirement: Port update and readback

Updating a valid endpoint port SHALL preserve the family and address value. Reading the port SHALL return the assigned unsigned value in the range from 0 through 65535.

#### Scenario: Set both port bounds

- **GIVEN** an IPv4 endpoint with address `192.0.2.7`
- **WHEN** the caller sets and reads back port zero and then port 65535
- **THEN** the reads SHALL return zero and 65535, respectively
- **AND** the family and address SHALL remain IPv4 and `192.0.2.7`

### Requirement: Wildcard detection

The endpoint address-presence predicate SHALL return false for the wildcard address and true for a corresponding non-wildcard loopback address, independently of the port. The IPv6 wildcard and loopback are defined in RFC 4291 §§2.5.2–2.5.3.

#### Scenario: Wildcard and loopback at different ports

- **GIVEN** endpoints for `0.0.0.0` and `127.0.0.1` and, with IPv6 endpoint support enabled, for `::` and `::1`
- **WHEN** the caller checks each endpoint with port zero and with port 80
- **THEN** both checks per wildcard endpoint SHALL return false
- **AND** both checks per loopback endpoint SHALL return true

### Requirement: Synchronous lookup of numeric loopback

Synchronous lookup of a numeric loopback literal SHALL return that address when the query requests its family or leaves the family unspecified and the host resolver supports the result.

#### Scenario: Lookup of a loopback literal in its own family

- **GIVEN** the local host resolver supports numeric loopback lookup for IPv4 and IPv6
- **WHEN** the caller looks up `127.0.0.1` and `::1`, each with its corresponding family and with family unspecified
- **THEN** each lookup SHALL succeed and return the corresponding input address in its own family

### Requirement: Numeric lookup with a different requested family

Synchronous numeric lookup in the verified host-resolver profile SHALL return a mapped IPv6 address for an IPv4 loopback queried as IPv6. It SHALL report failure for an IPv6 loopback queried as IPv4 when the resolver supplies no IPv4 result.

#### Scenario: IPv4 loopback queried as IPv6

- **GIVEN** the host resolver supplies the mapped IPv6 address for an IPv6 query of `127.0.0.1`
- **WHEN** the caller looks up `127.0.0.1` as IPv6
- **THEN** the result SHALL include the IPv6 address `::ffff:127.0.0.1`

#### Scenario: IPv6 loopback queried as IPv4

- **GIVEN** the host resolver supplies no IPv4 address for an IPv4 query of `::1`
- **WHEN** the caller looks up `::1` as IPv4
- **THEN** the lookup SHALL fail

### Requirement: IPv6 host lookup without IPv6 endpoint parsing

In a profile where the host resolver supports IPv6 but IPv6 endpoint parsing is disabled, synchronous host lookup SHALL be able to return the IPv6 addresses supplied by the resolver.

#### Scenario: IPv6 lookup in a profile with endpoint parsing disabled

- **GIVEN** IPv6 endpoint parsing is disabled and the host resolver supports numeric IPv6 loopback lookup
- **WHEN** the caller looks up `::1` with an explicit IPv6 family
- **THEN** the lookup SHALL return the IPv6 loopback address

### Requirement: Legacy IPv4 hostname lookup

The legacy hostname lookup SHALL return IPv4 address data for a local host name when the local resolver provides the corresponding IPv4 data.

#### Scenario: Legacy lookup of a local host

- **GIVEN** the local resolver supplies `127.0.0.1` for `address-fixture.localhost`
- **WHEN** the caller performs the legacy hostname lookup for that name
- **THEN** the result SHALL contain the IPv4 address `127.0.0.1`

### Requirement: Current host name

When the operating system supplies its current hostname, the host-name query SHALL return that hostname.

#### Scenario: Operating system host name is available

- **GIVEN** the operating system reports `address-fixture.localhost` as its current hostname
- **WHEN** the caller queries the current host name
- **THEN** the result SHALL be `address-fixture.localhost`

### Requirement: Loopback interface query

An interface address query directed at a numeric loopback destination without name resolution SHALL return a loopback address of the requested family when that loopback interface is available. If optional destination output is supplied, it SHALL contain the requested family and numeric destination address. The query SHALL also succeed when that output is omitted.

#### Scenario: Interface query for a local loopback destination

- **GIVEN** a local host profile with an available loopback interface for the requested family and IPv6 endpoint support enabled for the IPv6 case
- **WHEN** the caller queries the interface address without name resolution for `127.0.0.1` as IPv4 or `::1` as IPv6, both with and without optional destination output
- **THEN** each result SHALL be a loopback address of the requested family
- **AND** when optional destination output is supplied, it SHALL contain IPv4 and `127.0.0.1` for the IPv4 query or IPv6 and `::1` for the IPv6 query
