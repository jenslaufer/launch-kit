import axios from 'axios'

export const getBackendCommit = () => axios.get('/platform/health').then((r) => r.data.commit)
