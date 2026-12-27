# complete dialog extraction

## Why

The dialog package owns branches, route state and usages. Refresh sequencing, INVITE activity and REFER history still sit in the endpoint integration.

## What Changes

Move branch usage activity, REFER sequence tracking, target refresh selection and local Contact versioning into `dialog`. Keep the endpoint's single admission point for dialog, transaction and usage attachment. Preserve generation checks, fork claims, BYE handling, SIPS Contact policy and wire behavior.

## Impact

This package extraction preserves the accepted SIP and Go behavior.
