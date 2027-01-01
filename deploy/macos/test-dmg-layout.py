#!/usr/bin/env python3
"""Portable tests for the Finder records, run with python3 -I."""

import ctypes
import importlib.util
import json
from pathlib import Path
import sys
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
MODULE = importlib.util.spec_from_file_location('dmg_layout', HERE / 'dmg-layout.py')
layout = importlib.util.module_from_spec(MODULE)
MODULE.loader.exec_module(layout)


class FinderLayoutTest(unittest.TestCase):
    def setUp(self):
        self.path = HERE / 'dmg' / 'layout.json'
        self.spec = layout.load_layout(self.path)
        self.identity = (0xE0001234, 20, 21, 0xE0001235)
        self.alias = layout.alias_record(*self.identity)
        self.store = layout.make_store(self.spec, self.alias)

    def test_single_leaf_is_deterministic_and_valid(self):
        self.assertEqual(self.store, layout.make_store(self.spec, self.alias))
        layout.verify_store(self.store, self.spec, self.identity)
        records = layout.read_store(self.store)
        self.assertEqual(records['.', b'icvl'], b'icnv')
        self.assertEqual(records['.', b'vSrn'], b'\0\0\0\1')
        self.assertEqual(records['.', b'vstl'], b'icnv')
        options = layout.plistlib.loads(records['.', b'icvp'])
        self.assertEqual(options['iconSize'], 128.0)
        self.assertEqual(options['backgroundType'], 2)
        self.assertEqual(options['backgroundImageAlias'], records['.', b'pict'])
        self.assertEqual(records[layout.APP, b'Iloc'][-8:], b'\xff' * 6 + b'\0\0')

    @unittest.skipUnless(sys.platform == 'darwin', 'requires macOS CoreFoundation')
    def test_native_alias_to_bookmark(self):
        cf = ctypes.CDLL('/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation')
        cf.CFDataCreate.argtypes = (ctypes.c_void_p, ctypes.c_char_p, ctypes.c_long)
        cf.CFDataCreate.restype = ctypes.c_void_p
        cf.CFURLCreateBookmarkDataFromAliasRecord.argtypes = (ctypes.c_void_p, ctypes.c_void_p)
        cf.CFURLCreateBookmarkDataFromAliasRecord.restype = ctypes.c_void_p
        cf.CFRelease.argtypes = (ctypes.c_void_p,)
        cf.CFRelease.restype = None
        data = cf.CFDataCreate(None, self.alias, len(self.alias))
        self.assertTrue(data)
        try:
            bookmark = cf.CFURLCreateBookmarkDataFromAliasRecord(None, data)
            self.assertTrue(bookmark, 'CoreFoundation rejected the generated AliasRecord')
            cf.CFRelease(bookmark)
        finally:
            cf.CFRelease(data)

    def test_wrong_geometry_or_image_is_rejected(self):
        moved = {**self.spec, layout.APP: [self.spec[layout.APP][0], self.spec[layout.APP][1] + 1]}
        with self.assertRaisesRegex(ValueError, 'Wrong position'):
            layout.verify_store(self.store, moved, self.identity)
        other_image = (self.identity[0] + 1, *self.identity[1:])
        with self.assertRaisesRegex(ValueError, 'does not refer to this image'):
            layout.verify_store(self.store, self.spec, other_image)
        with self.assertRaisesRegex(ValueError, 'Finder window settings mismatch'):
            other_window = {**self.spec, 'window': [0, 0, *self.spec['window'][2:]]}
            layout.verify_store(self.store, other_window, self.identity)

    def test_toolbar_mutation_is_detected(self):
        settings = {**layout.window_settings(self.spec), 'ShowToolbar': True}
        with patch.object(layout, 'window_settings', return_value=settings):
            changed = layout.make_store(self.spec, self.alias)
        with self.assertRaisesRegex(ValueError, 'Finder window settings mismatch'):
            layout.verify_store(changed, self.spec, self.identity)

    def test_swapped_or_clipped_items_are_rejected(self):
        for offset in (self.spec[layout.DROP_TARGET], [4, 4]):
            with self.subTest(offset=offset):
                spec = {**self.spec, layout.APP: offset}
                with patch.object(Path, 'read_text', return_value=json.dumps(spec)):
                    with self.assertRaises(ValueError):
                        layout.load_layout(self.path)


class AppCatalogTest(unittest.TestCase):
    @staticmethod
    def entry(info, *, resource_size=0, resource_blocks=0, flags=2):
        record = bytearray(248)
        record[:4] = layout.pack('HH', 2, flags)
        record[48:80] = info
        record[168:184] = layout.pack('QII', resource_size, 2048, resource_blocks)
        return bytes(record)

    def test_reject_dirty_image_but_allow_known_placeholder_during_build(self):
        clean = self.entry(bytes(32))
        old = self.entry(bytes(10) + b'\xff' * 4 + bytes(18))
        self.assertEqual(layout.app_finder_info(clean, 'linkgate', False), bytes(32))
        with self.assertRaisesRegex(ValueError, 'Unexpected FinderInfo on linkgate'):
            layout.app_finder_info(old, 'linkgate', False)
        self.assertEqual(layout.app_finder_info(old, 'linkgate', True), old[48:80])

    def test_unexpected_metadata_is_never_normalized(self):
        for record, problem in (
            (self.entry(b'TEXT' + bytes(28)), 'FinderInfo'),
            (self.entry(bytes(32), resource_size=8), 'resource fork'),
            (self.entry(bytes(32), resource_blocks=1), 'resource fork'),
            (self.entry(bytes(32), flags=6), 'extended attributes'),
        ):
            with self.subTest(problem=problem), self.assertRaisesRegex(ValueError, problem):
                layout.app_finder_info(record, 'linkgate', True)


if __name__ == '__main__':
    unittest.main()
