import { EventEmitter } from 'node:events';

export interface CrashEvent {
  appId: string;
  appName: string;
  issueId: number;
  reportId: number;
  title: string;
  newIssue: boolean;
  regressed: boolean;
  device: string;
  version: string;
  at: number;
}

/** In-process pub/sub for the live dashboard (Server-Sent Events). */
export class Bus extends EventEmitter {
  constructor() {
    super();
    this.setMaxListeners(100);
  }
  publishCrash(e: CrashEvent): void {
    this.emit('crash', e);
  }
}
