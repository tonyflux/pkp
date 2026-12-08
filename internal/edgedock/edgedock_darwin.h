#ifndef PKP_EDGEDOCK_DARWIN_H
#define PKP_EDGEDOCK_DARWIN_H

void pkp_edgedock_place(void *nsWindow, int width, int height, int canvasWidth, int canvasHeight, int isLeft, double yRatio);
void pkp_edgedock_screen_metrics(void *nsWindow, int *outScreenWidth, int *outWorkHeight);
void pkp_edgedock_show(void *nsWindow);

#endif
