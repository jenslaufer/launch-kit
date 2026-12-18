// Every mount gets English i18n, so a view test that mounts a shared component
// with its own strings (BaseModal's close button) needs no plugin. A test that
// passes testI18n('de') installs after this one, and its locale wins.
import { config } from '@vue/test-utils'
import { testI18n } from './i18n.js'

config.global.plugins = [testI18n()]
