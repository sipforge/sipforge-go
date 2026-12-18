# xml-utilities Specification

## Purpose

Define the lexical XML element tree, parsing, construction, lookup, duplication, and serialization used by SIMPLE signaling packages.

## Requirements

### Requirement: Counted XML parsing

Given a live allocation context and a byte buffer with a zero byte at the supplied XML byte count, the parser SHALL parse the preceding counted bytes. A successful parse SHALL return one root element. The profile covers documents with one root where each element is an element-only parent, an ordinary text leaf, or empty, using the element forms in W3C XML 1.0 Fifth Edition §§2.1 and 3.1.

#### Scenario: Parse a counted root

- **GIVEN** a buffer containing `<R/>`, a zero byte, and `<S/>`
- **WHEN** the caller parses with a byte count of four
- **THEN** the parser SHALL return the root named `R`

#### Scenario: End tag beyond the supplied count

- **GIVEN** a buffer containing `<R>`, a zero byte, and `</R>`
- **WHEN** the caller parses with a byte count of three
- **THEN** the parser SHALL return no root

### Requirement: Parsed element tree

The parser SHALL expose each element as a counted name, ordered attributes, ordered child elements, and a single counted content value. Element and attribute names SHALL preserve source spelling, including letter case and prefixes. Attributes and children SHALL retain their respective source orders.

#### Scenario: Names and sibling order

- **WHEN** the caller parses `<X:R xmlns:X="urn:x" X:Mode="on"><C/><C></C><D/></X:R>`
- **THEN** the root name SHALL be `X:R`, with attributes named `xmlns:X` and `X:Mode` in that order and values `urn:x` and `on` respectively
- **AND** the root SHALL contain three distinct children named `C`, `C`, and `D` in that order
- **AND** each child SHALL have empty content and no children

#### Scenario: Whitespace around child elements

- **WHEN** the caller parses `<R>\n  <A/>\n\t<B/>\n</R>`, with the escapes denoting literal whitespace bytes
- **THEN** `R` SHALL have empty content and children `A` and `B` in that order

### Requirement: Parsed leaf text bytes

The parser SHALL skip leading space, horizontal tab, carriage return, and line feed in an ordinary text leaf and SHALL retain all subsequent content bytes. Content lengths SHALL count bytes.

#### Scenario: Leading and trailing whitespace

- **WHEN** the caller parses a leaf whose content bytes are ` \t\r\nfirst\r\nlast \t`, with the escapes denoting literal whitespace bytes
- **THEN** its content bytes SHALL be `first\r\nlast \t`

#### Scenario: Whitespace-only leaf

- **WHEN** the caller parses a leaf containing only space, horizontal tab, carriage return, and line feed
- **THEN** its content byte count SHALL be zero

#### Scenario: Multibyte leaf text

- **WHEN** the caller parses a leaf containing the UTF-8 bytes for `naïve`
- **THEN** its content SHALL contain those six bytes

### Requirement: Parsed quoted attribute bytes

For ordinary quoted attribute values without literal carriage returns or line feeds, the parser SHALL return the counted bytes within the quotes, including any surrounding and embedded spaces. It SHALL accept both quote styles and empty quoted values.

#### Scenario: Quoted values and byte lengths

- **WHEN** the caller parses `<R a=' x y ' b="café" c='' />` encoded in UTF-8
- **THEN** the attributes SHALL expose the five bytes ` x y `, the five UTF-8 bytes for `café`, and an empty value, respectively

### Requirement: Parsed XML reference spelling

The parser SHALL preserve the lexical spelling of predefined entity references and decimal and hexadecimal character references in ordinary leaf text and quoted attributes. Reference syntax is defined in W3C XML 1.0 Fifth Edition §§4.1 and 4.6.

#### Scenario: References in content and attributes

- **WHEN** the caller parses `<R v="&lt;&gt;&amp;&apos;&quot;&#65;&#x41;">&lt;&gt;&amp;&apos;&quot;&#65;&#x41;</R>`
- **THEN** the attribute value and leaf content SHALL each contain the literal bytes `&lt;&gt;&amp;&apos;&quot;&#65;&#x41;`

### Requirement: Omitted XML prolog and processing instructions

The parser SHALL accept and omit an ordinary XML 1.0 declaration before the root, leading comments, and ordinary processing instructions before the root or between children of an element-only parent. W3C XML 1.0 Fifth Edition §§2.5, 2.6, and 2.8 define these markup forms.

#### Scenario: Prolog and inter-child processing instruction

- **WHEN** the caller parses `<?xml version="1.0"?><!--lead--><?p lead?><R><A/><?p between?><B/></R>`
- **THEN** the parser SHALL return root `R` with empty content and exactly two children named `A` and `B` in that order

### Requirement: Parsed tree storage lifetime

The allocation context SHALL own the parsed element and attribute records, and nonempty parsed names, attribute values, and content SHALL borrow the corresponding input bytes. The parser SHALL leave the input bytes unchanged. Both the allocation context and backing input SHALL remain live while the caller uses the parsed tree.

#### Scenario: Borrowed lexical fields

- **GIVEN** a live allocation context and mutable input `<R a="x">y</R>` with the required zero byte
- **WHEN** the caller parses the input and then changes the opening tag name, attribute name, attribute value, and leaf content bytes in place
- **THEN** parsing itself SHALL have left the input unchanged
- **AND** while both lifetimes remain active the corresponding tree fields SHALL reflect the changed bytes at their original lengths

### Requirement: Sequential parsing result stability

Later serial parse calls in the same live allocation context SHALL leave earlier successful results usable while their backing input remains live and stable.

#### Scenario: Success followed by success and failure

- **GIVEN** a successful parse of `<A a="v"/>` with live, stable backing input
- **WHEN** the caller parses `<B/>` and then `<C>` in the same allocation context with separate live input buffers
- **THEN** the earlier result SHALL still expose root `A` and attribute `a` with value `v`

### Requirement: Ordinary XML parse failures

The parser SHALL return no root for empty input, plain nonmarkup text, an unclosed element, and an end tag whose name differs from the opening name after ASCII case folding.

#### Scenario: Empty or malformed input

- **WHEN** the caller parses each of the inputs `""` (zero bytes), `text`, `<R>`, and `<R></S>` separately
- **THEN** each call SHALL return no root

### Requirement: Constructed element and attribute bytes

The constructors SHALL create an element from a counted name and an attribute from a counted name and value. The constructed fields SHALL hold copies of the supplied counted bytes in the destination allocation context. A new element SHALL have empty content and no children or attributes. The attribute constructor SHALL accept a zero-length value.

#### Scenario: Counted inputs reused after construction

- **GIVEN** separate writable input buffers for an element name, attribute name, and attribute value, with no zero byte in any supplied range
- **WHEN** the caller constructs the element and attribute using those ranges and overwrites their input bytes
- **THEN** the constructed fields SHALL retain the original bytes and counts

#### Scenario: Empty constructor fields

- **WHEN** the caller constructs a new element and an attribute with a zero-length value
- **THEN** the element SHALL have empty content and no children or attributes
- **AND** the attribute SHALL have an empty value

### Requirement: Tree append order

Appending a detached child or attribute SHALL place it after the element's existing children or attributes, respectively.

#### Scenario: Append multiple children and attributes

- **WHEN** the caller appends children `B` then `A` and attributes `y` then `x` to an initially empty element
- **THEN** its child order SHALL be `B`, `A` and its attribute order SHALL be `y`, `x`

### Requirement: Independent subtree duplication

Duplicating an element into a separate live allocation context SHALL copy the selected element, its attributes, and its descendants with their counted fields and order intact. The duplicate SHALL have independent editable bytes and SHALL remain usable after the source context and source input cease to be available.

#### Scenario: Duplicate a nested branch

- **GIVEN** a parsed tree `<P><S z="v" a="w"><C>text</C><D/></S><T/></P>`
- **WHEN** the caller duplicates `S` into another context and then overwrites the source input and releases the source context
- **THEN** the duplicate root SHALL be `S`, with just the attributes `z="v"` and `a="w"` and children `C` and `D` in that order
- **AND** the duplicate SHALL retain the content `text` under `C` and contain neither `P` nor `T`

#### Scenario: Edit duplicate bytes while the source remains live

- **GIVEN** a duplicate of a live tree in a separate context
- **WHEN** the caller edits the duplicate's element name, attribute name and value, and leaf content bytes in place
- **THEN** the corresponding source fields SHALL retain their original bytes

### Requirement: ASCII element lookup comparisons

Element lookup SHALL compare ASCII names without regard to letter case and return the matching existing element with its stored name spelling.

#### Scenario: Case-insensitive element name

- **GIVEN** a parent with a child named `Tag`
- **WHEN** the caller looks for the direct child named `tAG`
- **THEN** lookup SHALL return the existing child with its name spelled `Tag`

### Requirement: Attribute lookup

Attribute lookup SHALL return the first matching attribute of the selected element in attribute order, or no match. It SHALL compare ASCII names and any supplied ASCII value without regard to letter case. An omitted value SHALL allow any value, while a supplied empty value SHALL match only an empty value.

#### Scenario: Name and optional value

- **GIVEN** an element with attributes `Mode="ON"` and `mode=""` in that order and a child with attribute `MODE="OFF"`
- **WHEN** the caller looks up `mOdE` on the element without a value
- **THEN** lookup SHALL return the existing attribute named `Mode`
- **AND** supplying value `on` SHALL return that same attribute
- **AND** supplying an empty value SHALL return the attribute named `mode`
- **AND** supplying value `off` SHALL return no match

### Requirement: Direct child lookup order

A named direct child lookup SHALL return the first matching direct child in sibling order, or no match if no direct child matches.

#### Scenario: Ignore a nested match

- **GIVEN** `<Root><Group><TAG/></Group><tag id="direct"/><Tag id="later"/></Root>`
- **WHEN** the caller searches the direct children of `Root` for `TaG`
- **THEN** lookup SHALL return the child with `id="direct"`

#### Scenario: No direct child match

- **GIVEN** `<Root><Group><TAG/></Group></Root>`
- **WHEN** the caller searches the direct children of `Root` for `TaG`
- **THEN** lookup SHALL return no match

### Requirement: Next sibling lookup order

Given a current child of the selected parent, a named next sibling lookup SHALL return the first matching sibling following the current element in sibling order. It SHALL return no match after the last matching sibling.

#### Scenario: Later match and no wraparound

- **GIVEN** consecutive siblings named `tag`, `Tail`, and `Tag`
- **WHEN** the caller searches for the next `TaG` after the first sibling
- **THEN** lookup SHALL return the last sibling
- **AND** searching for the next `TaG` after that sibling SHALL return no match

### Requirement: Element lookup predicates

Direct child lookup SHALL accept a name, a predicate, or both. With a predicate, lookup SHALL synchronously pass each eligible child and the caller's context to the predicate in child order. A supplied name SHALL limit eligibility to matching elements. Lookup SHALL return the first element the predicate accepts, or no match if no eligible element is accepted.

#### Scenario: Direct predicate with caller context

- **GIVEN** `<Root><Group><Tag id="nested"/></Group><Tag id="first"/><Tag id="last"/></Root>`
- **WHEN** the caller searches direct children for `TaG` with a predicate that checks each candidate's ID against a caller-supplied context containing `last`
- **THEN** the predicate SHALL receive the existing children with IDs `first` and `last` in order, together with the supplied context, before lookup returns
- **AND** lookup SHALL return the child with `id="last"`

#### Scenario: Predicate rejects every eligible element

- **GIVEN** `<Root><Group><Tag/></Group><Tag/></Root>`
- **WHEN** the caller searches direct children for `Tag` with a predicate that rejects every eligible child
- **THEN** lookup SHALL return no match

### Requirement: Ordered XML serialization

Given sufficient destination capacity, serialization SHALL emit the selected element and its subtree as XML with stored name spellings and with attributes and children in tree order. The supported output profile uses XML-valid UTF-8 lexical names, text, and nonempty attribute values, with the caller supplying reference spellings where needed.

#### Scenario: Serialize ordered attributes and children

- **GIVEN** an element `R` with attributes `z="one"` and `a="two"` and child elements `B` and `A` in those orders
- **WHEN** the caller serializes it into a sufficiently large buffer
- **THEN** the result SHALL contain root `R` with attributes `z` then `a` and children `B` then `A`

### Requirement: Serialized lexical bytes

Serialization SHALL preserve the supplied UTF-8 bytes and lexical reference spellings in supported leaf text and attribute values. W3C XML 1.0 Fifth Edition §§2.4, 3.1, and 4.1 define the applicable text, attribute, and reference syntax.

#### Scenario: Preserve text and attribute reference spelling

- **GIVEN** a leaf with UTF-8 content `naïve &lt;&#65;` and an attribute value `café &amp;&#x41;`
- **WHEN** the caller serializes the leaf into a sufficiently large buffer
- **THEN** the output SHALL retain both byte sequences in the corresponding lexical positions

### Requirement: Optional XML declaration

With sufficient capacity, serialization SHALL emit an XML declaration specifying version 1.0 and UTF-8 before the root when the caller enables the declaration. It SHALL omit the declaration when disabled. W3C XML 1.0 Fifth Edition §§2.8 and 4.3.3 define declaration and encoding syntax.

#### Scenario: Explicit declaration modes

- **WHEN** the caller serializes the same element with sufficient capacity once with the declaration enabled and once with it disabled
- **THEN** the enabled result SHALL start with a declaration specifying XML 1.0 and UTF-8
- **AND** the disabled result SHALL contain the element without an XML declaration

### Requirement: Serialized byte count

A successful serialization SHALL return the number of XML output bytes written to the supplied writable destination, including any emitted declaration or formatting. It SHALL write within the supplied capacity and SHALL NOT append a zero terminator.

#### Scenario: Count multibyte output

- **GIVEN** a UTF-8 leaf with multibyte content and a sufficiently large destination prefilled with nonzero sentinel bytes and backed by additional bytes outside its supplied capacity
- **WHEN** the caller serializes the leaf with sufficient capacity
- **THEN** the returned count SHALL cover the complete serialized XML bytes, including any emitted declaration or formatting, and serialization SHALL leave the byte after the counted output and all bytes outside the supplied capacity untouched

### Requirement: Serialization failure for insufficient capacity

When the declaration is disabled and the positive destination capacity cannot hold the complete root output, serialization SHALL return failure and SHALL leave bytes outside the supplied capacity untouched. It MAY leave partial XML within the supplied destination.

#### Scenario: One byte cannot contain the root

- **WHEN** the caller serializes an element named `Root` with the declaration disabled into a destination of capacity one byte with a nonzero sentinel byte immediately beyond that capacity
- **THEN** serialization SHALL report failure and the sentinel byte SHALL retain its original value
