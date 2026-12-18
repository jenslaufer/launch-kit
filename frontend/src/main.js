import { createApp } from 'vue'
import { createPinia } from 'pinia'
import './style.css'
import App from './App.vue'
import router from './router/index.js'
import { applyTheme } from './theme.js'
import { i18n } from './i18n.js'

applyTheme()
document.documentElement.lang = i18n.global.locale.value

const app = createApp(App)
app.use(createPinia())
app.use(router)
app.use(i18n)
app.mount('#app')
