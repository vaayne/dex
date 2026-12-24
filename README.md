# RSS service review

PR #854 at 9c25bb04, based on #853 at beb90db5.

The browser used an isolated Dex server and two local HTTPS feeds. Each feed contained four articles. The article server returned HTTP 403 for one item per feed. The second feed returned HTTP 503 on the first manual check and recovered on retry. No production data was used.

## Mobile

### List

| Light | Dark |
| --- | --- |
| ![Light](mobile-light-01-list.png) | ![Dark](mobile-dark-01-list.png) |

### Empty

| Light | Dark |
| --- | --- |
| ![Light](mobile-light-02-empty.png) | ![Dark](mobile-dark-02-empty.png) |

### Subscribe

| Light | Dark |
| --- | --- |
| ![Light](mobile-light-03-subscribe.png) | ![Dark](mobile-dark-03-subscribe.png) |

### Sources

| Light | Dark |
| --- | --- |
| ![Light](mobile-light-04-sources.png) | ![Dark](mobile-dark-04-sources.png) |

### Read

| Light | Dark |
| --- | --- |
| ![Light](mobile-light-05-read.png) | ![Dark](mobile-dark-05-read.png) |

### Restricted

| Light | Dark |
| --- | --- |
| ![Light](mobile-light-06-restricted.png) | ![Dark](mobile-dark-06-restricted.png) |

### Notify

| Light | Dark |
| --- | --- |
| ![Light](mobile-light-07-notify.png) | ![Dark](mobile-dark-07-notify.png) |

### Failure

| Light | Dark |
| --- | --- |
| ![Light](mobile-light-08-failure.png) | ![Dark](mobile-dark-08-failure.png) |

### Search

| Light | Dark |
| --- | --- |
| ![Light](mobile-light-09-search.png) | ![Dark](mobile-dark-09-search.png) |

## Desktop

### List

| Light | Dark |
| --- | --- |
| ![Light](desktop-light-01-list.png) | ![Dark](desktop-dark-01-list.png) |

### Empty

| Light | Dark |
| --- | --- |
| ![Light](desktop-light-02-empty.png) | ![Dark](desktop-dark-02-empty.png) |

### Subscribe

| Light | Dark |
| --- | --- |
| ![Light](desktop-light-03-subscribe.png) | ![Dark](desktop-dark-03-subscribe.png) |

### Sources

| Light | Dark |
| --- | --- |
| ![Light](desktop-light-04-sources.png) | ![Dark](desktop-dark-04-sources.png) |

### Read

| Light | Dark |
| --- | --- |
| ![Light](desktop-light-05-read.png) | ![Dark](desktop-dark-05-read.png) |

### Restricted

| Light | Dark |
| --- | --- |
| ![Light](desktop-light-06-restricted.png) | ![Dark](desktop-dark-06-restricted.png) |

### Notify

| Light | Dark |
| --- | --- |
| ![Light](desktop-light-07-notify.png) | ![Dark](desktop-dark-07-notify.png) |

### Failure

| Light | Dark |
| --- | --- |
| ![Light](desktop-light-08-failure.png) | ![Dark](desktop-dark-08-failure.png) |

### Search

| Light | Dark |
| --- | --- |
| ![Light](desktop-light-09-search.png) | ![Dark](desktop-dark-09-search.png) |

## Before and after

![compare-integrations-plugins-desktop-dark](compare-integrations-plugins-desktop-dark.png)

![compare-integrations-plugins-desktop-light](compare-integrations-plugins-desktop-light.png)

![compare-integrations-plugins-mobile-dark](compare-integrations-plugins-mobile-dark.png)

![compare-integrations-plugins-mobile-light](compare-integrations-plugins-mobile-light.png)

